package attest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// kindOrder lists tasks, then nodes, then the run.
var kindOrder = map[string]int{SubjectKindTask: 0, SubjectKindNode: 1, SubjectKindRun: 2}

// Bundle assembles a run's evidence bundle: its attestations and the server
// and runner keys that signed them (DESIGN §19.4).
func Bundle(ctx context.Context, q *db.Queries, run db.Run) (evidence.Bundle, error) {
	b := evidence.Bundle{Version: evidence.BundleVersion, RunID: audit.UUIDString(run.ID),
		Attestations: []evidence.Attestation{}, Keys: []evidence.Key{}}
	rows, err := q.ListRunAttestations(ctx, run.ID)
	if err != nil {
		return b, fmt.Errorf("bundle: %w", err)
	}
	nodes, err := q.ListNodes(ctx, run.ID)
	if err != nil {
		return b, fmt.Errorf("bundle: %w", err)
	}
	nodeID := map[pgtype.UUID]string{}
	for _, n := range nodes {
		nodeID[n.ID] = evidence.NodeIDOf(n.NodeKey, int(n.Visit), itemIndex(n))
	}
	for k := 0; k <= 2; k++ {
		for _, r := range rows {
			if kindOrder[r.SubjectKind] != k {
				continue
			}
			var env evidence.Envelope
			if err := json.Unmarshal(r.Envelope, &env); err != nil {
				return b, fmt.Errorf("bundle: attestation %s: %w", audit.UUIDString(r.ID), err)
			}
			id := audit.UUIDString(r.SubjectID)
			if r.SubjectKind == SubjectKindNode {
				id = nodeID[r.SubjectID]
			}
			b.Attestations = append(b.Attestations, evidence.Attestation{Kind: r.SubjectKind, ID: id, Envelope: env})
		}
	}
	keys, err := q.ListServerKeys(ctx)
	if err != nil {
		return b, fmt.Errorf("bundle: %w", err)
	}
	for _, k := range keys {
		b.Keys = append(b.Keys, evidence.Key{KeyID: k.KeyID, PublicKey: k.PublicKey, Owner: evidence.OwnerServer})
	}
	tasks, err := q.ListTasks(ctx, run.ID)
	if err != nil {
		return b, fmt.Errorf("bundle: %w", err)
	}
	seen := map[pgtype.UUID]bool{}
	for _, t := range tasks {
		if !t.RunnerID.Valid || seen[t.RunnerID] {
			continue
		}
		seen[t.RunnerID] = true
		r, err := q.GetRunner(ctx, t.RunnerID)
		if err != nil {
			return b, fmt.Errorf("bundle: runner %s: %w", audit.UUIDString(t.RunnerID), err)
		}
		b.Keys = append(b.Keys, evidence.Key{KeyID: r.KeyID, PublicKey: r.PublicKey,
			Owner: "runner:" + audit.UUIDString(r.ID), Isolation: r.Isolation})
	}
	return b, nil
}
