package audit

import (
	"bytes"
	"context"
	"crypto"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// CheckpointPayloadType is the DSSE payload type of audit checkpoints.
const CheckpointPayloadType = "application/vnd.bloomery.audit-checkpoint+json"

// DefaultCheckpointInterval is how often the server signs checkpoints.
const DefaultCheckpointInterval = time.Hour

// CheckpointBody is what a checkpoint signs.
type CheckpointBody struct {
	OrgID    string `json:"orgId"`
	LastID   int64  `json:"lastId"`
	LastHash string `json:"lastHash"` // hex
	At       string `json:"at"`
}

// Checkpoint signs the org's chain head (DESIGN §20). It does nothing when
// the chain is empty or the head is already checkpointed. Run it in a
// transaction; it takes the chain lock so the head cannot move meanwhile.
func Checkpoint(ctx context.Context, q *db.Queries, s evidence.Signer, org pgtype.UUID, now time.Time) (bool, error) {
	if err := q.LockAuditChain(ctx, org); err != nil {
		return false, fmt.Errorf("checkpoint: lock chain: %w", err)
	}
	head, err := q.LastAudit(ctx, org)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checkpoint: read head: %w", err)
	}
	last, err := q.LastAuditCheckpoint(ctx, org)
	switch {
	case err == nil && last.LastID == head.ID:
		return false, nil
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return false, fmt.Errorf("checkpoint: read last: %w", err)
	}
	body, err := json.Marshal(CheckpointBody{OrgID: UUIDString(org), LastID: head.ID, LastHash: hex.EncodeToString(head.Hash),
		At: now.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return false, fmt.Errorf("checkpoint: %w", err)
	}
	env, err := evidence.Sign(ctx, s, CheckpointPayloadType, body)
	if err != nil {
		return false, fmt.Errorf("checkpoint: %w", err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return false, fmt.Errorf("checkpoint: %w", err)
	}
	if err := q.InsertAuditCheckpoint(ctx, db.InsertAuditCheckpointParams{OrgID: org, LastID: head.ID, LastHash: head.Hash,
		KeyID: s.KeyID(), Envelope: raw, CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
		return false, fmt.Errorf("checkpoint: store: %w", err)
	}
	return true, nil
}

// serverKeys loads the keys checkpoints may be signed with.
func serverKeys(ctx context.Context, q *db.Queries) (map[string]crypto.PublicKey, error) {
	rows, err := q.ListServerKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("load server keys: %w", err)
	}
	keys := make(map[string]crypto.PublicKey, len(rows))
	for _, r := range rows {
		pub, err := x509.ParsePKIXPublicKey(r.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("server key %s: %w", r.KeyID, err)
		}
		keys[r.KeyID] = pub
	}
	return keys, nil
}

// checkCheckpoints checks each checkpoint's signature and that the chain
// still has its head: hashes holds the recomputed hash of every checkpointed
// id, lastID the chain's last verified id.
func checkCheckpoints(cps []db.AuditCheckpoint, keys map[string]crypto.PublicKey, org pgtype.UUID,
	hashes map[int64][]byte, lastID int64) error {
	for _, cp := range cps {
		var env evidence.Envelope
		if err := json.Unmarshal(cp.Envelope, &env); err != nil {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpoint %d is unreadable: %v", cp.ID, err)}
		}
		if _, err := env.VerifySignature(keys); err != nil || env.PayloadType != CheckpointPayloadType {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpoint %d signature: %v", cp.ID, err)}
		}
		var body CheckpointBody
		if err := json.Unmarshal(env.Payload, &body); err != nil {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpoint %d payload: %v", cp.ID, err)}
		}
		if body.OrgID != UUIDString(org) || body.LastID != cp.LastID || body.LastHash != hex.EncodeToString(cp.LastHash) {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpoint %d row does not match what was signed", cp.ID)}
		}
		if cp.LastID > lastID {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpoint %d covers entry %d, but the chain ends at %d: entries were removed", cp.ID, cp.LastID, lastID)}
		}
		got, ok := hashes[cp.LastID]
		if !ok {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("checkpointed entry %d is missing", cp.LastID)}
		}
		if !bytes.Equal(got, cp.LastHash) {
			return &ChainError{ID: cp.LastID, Reason: fmt.Sprintf("entry %d differs from checkpoint %d: the chain was rewritten", cp.LastID, cp.ID)}
		}
	}
	return nil
}

// RunCheckpoints signs a checkpoint of every org's chain at start and then
// every interval (zero: DefaultCheckpointInterval) until ctx ends.
func RunCheckpoints(ctx context.Context, st *store.Store, s evidence.Signer, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = DefaultCheckpointInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := CheckpointAll(ctx, st, s, time.Now()); err != nil && ctx.Err() == nil {
			log.ErrorContext(ctx, "audit checkpoint", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// CheckpointAll checkpoints every org that has audit entries.
func CheckpointAll(ctx context.Context, st *store.Store, s evidence.Signer, now time.Time) error {
	orgs, err := st.Queries().ListAuditOrgs(ctx)
	if err != nil {
		return fmt.Errorf("checkpoint: list orgs: %w", err)
	}
	for _, org := range orgs {
		if err := st.InTx(ctx, func(q *db.Queries) error {
			_, err := Checkpoint(ctx, q, s, org, now)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
