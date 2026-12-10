// Package audit implements the hash-chained audit log (DESIGN §20).
//
// Each org has its own chain: hash = sha256(prev_hash || JCS(entry)), where
// entry is {orgId, ts, actor, action, target, data} and prev_hash is empty
// for the first entry. Appends take a per-org advisory lock, so they must run
// inside the transaction of the action they record.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// tsLayout fixes the timestamp text that is hashed. Postgres stores
// microseconds, so timestamps are truncated to microseconds before hashing.
const tsLayout = "2006-01-02T15:04:05.000000Z"

// Entry is one audited action.
type Entry struct {
	OrgID  pgtype.UUID
	Time   time.Time
	Actor  string
	Action string
	// Target identifies what was acted on, e.g. "Workflow project/core-gl/feature-delivery".
	Target string
	// Data is a JSON object with details; nil means {}.
	Data json.RawMessage
}

// Append adds e to its org's chain and returns the new entry's id.
func Append(ctx context.Context, q *db.Queries, e Entry) (int64, error) {
	if !e.OrgID.Valid {
		return 0, errors.New("append audit entry: missing org id")
	}
	if err := q.LockAuditChain(ctx, e.OrgID); err != nil {
		return 0, fmt.Errorf("append audit entry: lock chain: %w", err)
	}
	prev, err := q.LastAuditHash(ctx, e.OrgID)
	if errors.Is(err, pgx.ErrNoRows) {
		prev = nil
	} else if err != nil {
		return 0, fmt.Errorf("append audit entry: read previous hash: %w", err)
	}
	ts := e.Time.UTC().Truncate(time.Microsecond)
	data := e.Data
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	hash, err := computeHash(prev, e.OrgID, ts, e.Actor, e.Action, e.Target, data)
	if err != nil {
		return 0, fmt.Errorf("append audit entry: %w", err)
	}
	id, err := q.InsertAudit(ctx, db.InsertAuditParams{
		OrgID: e.OrgID, Ts: pgtype.Timestamptz{Time: ts, Valid: true},
		Actor: e.Actor, Action: e.Action, Target: e.Target,
		Data: data, PrevHash: prev, Hash: hash,
	})
	if err != nil {
		return 0, fmt.Errorf("append audit entry: insert: %w", err)
	}
	return id, nil
}

func computeHash(prev []byte, org pgtype.UUID, ts time.Time, actor, action, target string, data []byte) ([]byte, error) {
	entry, err := json.Marshal(struct {
		OrgID  string          `json:"orgId"`
		Ts     string          `json:"ts"`
		Actor  string          `json:"actor"`
		Action string          `json:"action"`
		Target string          `json:"target"`
		Data   json.RawMessage `json:"data"`
	}{UUIDString(org), ts.UTC().Format(tsLayout), actor, action, target, data})
	if err != nil {
		return nil, fmt.Errorf("encode entry: %w", err)
	}
	canonical, err := jcs.Transform(entry)
	if err != nil {
		return nil, fmt.Errorf("canonicalize entry: %w", err)
	}
	h := sha256.New()
	h.Write(prev)
	h.Write(canonical)
	return h.Sum(nil), nil
}

// UUIDString formats a UUID in its canonical 8-4-4-4-12 form.
func UUIDString(u pgtype.UUID) string {
	b := u.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ChainError reports the first entry that breaks the chain.
type ChainError struct {
	ID     int64
	Reason string
}

func (e *ChainError) Error() string { return fmt.Sprintf("audit entry %d: %s", e.ID, e.Reason) }

// VerifyResult summarizes a verified chain.
type VerifyResult struct {
	Entries  int64
	LastID   int64
	LastHash []byte
	// Checkpoints is the number of signed checkpoints that matched.
	Checkpoints int64
}

const verifyPageSize = 1000

// Verify recomputes the org's whole chain and checks its signed checkpoints.
// It returns a *ChainError for the first entry whose prev_hash or hash does
// not match, or the entry of the first checkpoint the chain no longer
// agrees with (a rewritten or truncated tail).
func Verify(ctx context.Context, q *db.Queries, org pgtype.UUID) (VerifyResult, error) {
	var res VerifyResult
	cps, err := q.ListAuditCheckpoints(ctx, org)
	if err != nil {
		return res, fmt.Errorf("verify audit chain: checkpoints: %w", err)
	}
	keys, err := serverKeys(ctx, q)
	if err != nil {
		return res, fmt.Errorf("verify audit chain: %w", err)
	}
	hashes := make(map[int64][]byte, len(cps))
	for _, cp := range cps {
		hashes[cp.LastID] = nil
	}
	var prev []byte
	for {
		rows, err := q.ListAudit(ctx, db.ListAuditParams{OrgID: org, ID: res.LastID, Limit: verifyPageSize})
		if err != nil {
			return res, fmt.Errorf("verify audit chain: %w", err)
		}
		for _, r := range rows {
			if !bytes.Equal(r.PrevHash, prev) {
				return res, &ChainError{ID: r.ID, Reason: "prev_hash does not match the previous entry's hash"}
			}
			want, err := computeHash(prev, r.OrgID, r.Ts.Time, r.Actor, r.Action, r.Target, r.Data)
			if err != nil {
				return res, fmt.Errorf("verify audit chain: entry %d: %w", r.ID, err)
			}
			if !bytes.Equal(r.Hash, want) {
				return res, &ChainError{ID: r.ID, Reason: "hash does not match the entry's content"}
			}
			if _, ok := hashes[r.ID]; ok {
				hashes[r.ID] = r.Hash
			}
			prev = r.Hash
			res.Entries++
			res.LastID = r.ID
			res.LastHash = r.Hash
		}
		if len(rows) < verifyPageSize {
			for id, h := range hashes {
				if h == nil {
					delete(hashes, id)
				}
			}
			if err := checkCheckpoints(cps, keys, org, hashes, res.LastID); err != nil {
				return res, err
			}
			res.Checkpoints = int64(len(cps))
			return res, nil
		}
	}
}
