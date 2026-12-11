package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// ErrUnknownHook means no project accepts webhooks at that address.
var ErrUnknownHook = errors.New("no project accepts webhooks here")

// DeliverInbound turns a verified inbound webhook into a signal for every
// running run of project on ev.Branch (every running run when the event
// names no branch), waking them (DESIGN §21). The project's repository must
// be on provider. It returns the signal ids.
func (s *Service) DeliverInbound(ctx context.Context, provider, project string, ev scm.InboundEvent) ([]string, error) {
	spec, err := s.projectSpec(ctx, project)
	if errors.Is(err, resource.ErrNotFound) || (err == nil && spec.Repo.Provider != provider) {
		return nil, ErrUnknownHook
	}
	if err != nil {
		return nil, err
	}
	ref := "project/" + project
	if ev.Signal == "" || len(ev.Signal) > 128 {
		return nil, reject(ref, resource.ReasonInvalid, "signal", "the provider mapped the webhook to no signal name")
	}
	payload := ev.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > MaxPayloadBytes {
		return nil, reject(ref, resource.ReasonInvalid, "payload", "must be a JSON object of at most %d bytes", MaxPayloadBytes)
	}
	ids, err := s.store.Queries().ListRunsForInbound(ctx, db.ListRunsForInboundParams{Project: project, Branch: ev.Branch})
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	actor := "hook/" + provider
	var out []string
	for _, id := range ids {
		err := s.store.InTx(ctx, func(q *db.Queries) error {
			row, _, _, err := lockedRun(ctx, q, id)
			if err != nil {
				return err
			}
			if engine.RunStatus(row.Status).Terminal() {
				return nil
			}
			now := s.now()
			sig, err := q.InsertSignal(ctx, db.InsertSignalParams{RunID: id, Name: ev.Signal, Payload: raw, SentBy: actor,
				CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}})
			if err != nil {
				return fmt.Errorf("insert signal: %w", err)
			}
			out = append(out, audit.UUIDString(sig.ID))
			return record(ctx, q, row, actor, "run.signal", EventSignalReceived, map[string]any{"runId": audit.UUIDString(id),
				"signal": ev.Signal, "signalId": audit.UUIDString(sig.ID), "branch": ev.Branch, "inbound": provider}, now)
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}
