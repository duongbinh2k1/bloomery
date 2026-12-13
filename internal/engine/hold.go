package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Events of held runs (ADR 0067).
const (
	EventRunHeld    = "dev.bloomery.run.held"
	EventRunResumed = "dev.bloomery.run.resumed"
)

// maxHeldReason bounds the stored reason; a panic can carry a long one.
const maxHeldReason = 2000

// hold stops reconciling a run the engine cannot process: it records why
// and drops the wakeup, so the run neither fails nor loops (ADR 0067).
func hold(ctx context.Context, q *db.Queries, run db.Run, cause error, now time.Time) error {
	reason := cause.Error()
	if len(reason) > maxHeldReason {
		reason = reason[:maxHeldReason] + "…"
	}
	if err := q.HoldRun(ctx, db.HoldRunParams{ID: run.ID, Now: ts(now), Reason: pgtype.Text{String: reason, Valid: true}}); err != nil {
		return fmt.Errorf("hold run: %w", err)
	}
	if err := q.DeleteWakeup(ctx, run.ID); err != nil {
		return fmt.Errorf("drop wakeup: %w", err)
	}
	data := map[string]any{"runId": idString(run.ID), "reason": reason}
	if err := enqueueEvent(ctx, q, Event{Type: EventRunHeld, Subject: "run/" + idString(run.ID), Data: data}, now); err != nil {
		return err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	_, err = audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: EngineActor, Action: "run.held",
		Target: "run/" + idString(run.ID), Data: raw})
	return err
}
