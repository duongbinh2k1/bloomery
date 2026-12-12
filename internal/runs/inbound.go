package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ErrUnknownHook means no project accepts webhooks at that address.
var ErrUnknownHook = errors.New("no project accepts webhooks here")

// ErrDuplicateDelivery means the provider's delivery id was already
// handled: a replay or a redelivery (DESIGN §28).
var ErrDuplicateDelivery = errors.New("webhook delivery already handled")

// InboundDeliveryRetention is how long delivery ids are remembered.
const InboundDeliveryRetention = 30 * 24 * time.Hour

// InboundResult is what a verified webhook led to.
type InboundResult struct {
	// Signals are the ids of the signals sent to runs.
	Signals []string
	// Runs are the ids of the runs an issue event started (ADR 0029).
	Runs []string
}

// DeliverInbound handles a verified inbound webhook for project, whose
// repository must be on provider. A signal goes to every running run of
// the project on ev.Branch (every running run when the event names no
// branch), waking them (DESIGN §21); an issue event may link an identity
// or start runs (ADR 0029).
func (s *Service) DeliverInbound(ctx context.Context, provider, project string, ev scm.InboundEvent) (InboundResult, error) {
	spec, err := s.hookProject(ctx, project)
	if err != nil {
		return InboundResult{}, err
	}
	if spec.Repo.Provider != provider {
		return InboundResult{}, ErrUnknownHook
	}
	return s.deliver(ctx, provider, project, spec, ev)
}

// hookProject loads the project a webhook names; an unknown project is
// ErrUnknownHook.
func (s *Service) hookProject(ctx context.Context, project string) (api.ProjectSpec, error) {
	spec, err := s.projectSpec(ctx, project)
	if errors.Is(err, resource.ErrNotFound) {
		return api.ProjectSpec{}, ErrUnknownHook
	}
	return spec, err
}

// deliver handles a verified event for project, once per delivery id: it
// signals the project's running runs on ev.Branch, or handles an issue
// event. provider names the sender in the audit record and in the
// delivery ids it remembers.
func (s *Service) deliver(ctx context.Context, provider, project string, spec api.ProjectSpec, ev scm.InboundEvent) (InboundResult, error) {
	ref := "project/" + project
	var raw []byte
	var err error
	if ev.Issue == nil {
		if ev.Signal == "" || len(ev.Signal) > 128 {
			return InboundResult{}, reject(ref, resource.ReasonInvalid, "signal", "the provider mapped the webhook to no signal name")
		}
		payload := ev.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		raw, err = json.Marshal(payload)
		if err != nil || len(raw) > MaxPayloadBytes {
			return InboundResult{}, reject(ref, resource.ReasonInvalid, "payload", "must be a JSON object of at most %d bytes", MaxPayloadBytes)
		}
	}
	var res InboundResult
	err = s.deliverOnce(ctx, provider, project, ev.DeliveryID, func() error {
		if ev.Issue != nil {
			src, iev := s.scmIssue(provider, spec.Repo, *ev.Issue)
			ids, err := s.onIssue(ctx, src, project, ev.DeliveryID, iev)
			res.Runs = ids
			return err
		}
		if ev.MergedMR != "" {
			if err := s.markMerged(ctx, provider, project, ev.MergedMR); err != nil {
				return err
			}
		}
		ids, err := s.signalRuns(ctx, provider, project, ev, raw)
		res.Signals = ids
		return err
	})
	return res, err
}

// deliverOnce runs handle unless the delivery id was handled before
// (ErrDuplicateDelivery). When handle fails the id is forgotten, so the
// provider's retry gets through. An empty id is not deduplicated.
func (s *Service) deliverOnce(ctx context.Context, provider, project, id string, handle func() error) error {
	if id == "" {
		return handle()
	}
	if err := s.recordDelivery(ctx, provider, project, id); err != nil {
		return err
	}
	err := handle()
	if err != nil {
		_ = s.store.Queries().ForgetInboundDelivery(context.WithoutCancel(ctx), db.ForgetInboundDeliveryParams{
			Provider: provider, Project: project, DeliveryID: id})
	}
	return err
}

// signalRuns sends the signal to every running run of project on
// ev.Branch and returns the signal ids.
func (s *Service) signalRuns(ctx context.Context, provider, project string, ev scm.InboundEvent, raw []byte) ([]string, error) {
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

// markMerged records that the project's merge request mrID was merged,
// for process metrics (DESIGN §22.2).
func (s *Service) markMerged(ctx context.Context, provider, project, mrID string) error {
	return s.store.InTx(ctx, func(q *db.Queries) error {
		now := s.now()
		rows, err := q.MarkMergeRequestMerged(ctx, db.MarkMergeRequestMergedParams{Project: project, Provider: provider,
			ExternalID: mrID, MergedAt: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return fmt.Errorf("mark merge request merged: %w", err)
		}
		for _, m := range rows {
			run, err := q.GetRun(ctx, m.RunID)
			if err != nil {
				return fmt.Errorf("load run: %w", err)
			}
			if err := record(ctx, q, run, "hook/"+provider, "mr.merged", EventMRMerged, map[string]any{
				"runId": audit.UUIDString(m.RunID), "mergeRequest": mrID, "url": m.Url}, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// recordDelivery remembers a delivery id, or returns ErrDuplicateDelivery
// when it was seen before. It also forgets ids past the retention.
func (s *Service) recordDelivery(ctx context.Context, provider, project, id string) error {
	if len(id) > 128 {
		return reject("project/"+project, resource.ReasonInvalid, "deliveryId", "at most 128 characters")
	}
	now := s.now()
	if err := s.store.Queries().PruneInboundDeliveries(ctx, pgtype.Timestamptz{Time: now.Add(-InboundDeliveryRetention), Valid: true}); err != nil {
		return fmt.Errorf("prune deliveries: %w", err)
	}
	n, err := s.store.Queries().RecordInboundDelivery(ctx, db.RecordInboundDeliveryParams{Provider: provider, Project: project,
		DeliveryID: id, ReceivedAt: pgtype.Timestamptz{Time: now, Valid: true}})
	if err != nil {
		return fmt.Errorf("record delivery: %w", err)
	}
	if n == 0 {
		return ErrDuplicateDelivery
	}
	return nil
}
