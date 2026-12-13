package runnerapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// budgetSpentError reports a task whose earlier leases spent its budget.
type budgetSpentError struct {
	SpentUSD, MaxUSD float64
}

func (e *budgetSpentError) Error() string {
	return fmt.Sprintf("earlier leases spent the task's budget ($%.2f of $%.2f)", e.SpentUSD, e.MaxUSD)
}

// spentByEarlierLeases is what the task's earlier keys spent, read now:
// the larger of the gateway's figure and what the task was charged for
// each key (ADR 0069). A failed read fails the lease rather than issue a
// key with the whole budget again.
func (s *Service) spentByEarlierLeases(ctx context.Context, gw gateway.Gateway, task pgtype.UUID) (float64, error) {
	if !gw.Info().AuthoritativeUsage {
		return 0, nil
	}
	keys, err := s.store.Queries().ListTaskGatewayKeys(ctx, task)
	if err != nil {
		return 0, fmt.Errorf("list the task's gateway keys: %w", err)
	}
	spent := 0.0
	for _, k := range keys {
		charged := float(k.ChargedUsd)
		u, err := gw.Usage(ctx, k.KeyID)
		switch {
		case errors.Is(err, gateway.ErrUnknownKey):
			spent += charged
		case err != nil:
			return 0, fmt.Errorf("read an earlier lease's gateway usage: %w", err)
		default:
			spent += max(u.SpendUSD, charged)
		}
	}
	return spent, nil
}

// failSpentTask fails a task just leased whose budget earlier leases spent,
// so the runner gets no lease and the engine sees the failure.
func (s *Service) failSpentTask(ctx context.Context, t db.Task, spent *budgetSpentError) error {
	now := s.now()
	terr, err := json.Marshal(engine.Error{Code: engine.ErrCodeBudget, Message: spent.Error()})
	if err != nil {
		return fmt.Errorf("encode error: %w", err)
	}
	return s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, t.RunID); err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		row, err := q.FinishTask(ctx, db.FinishTaskParams{ID: t.ID, Status: string(engine.TaskFailed), Error: terr, FinishedAt: ts(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // finished meanwhile
		}
		if err != nil {
			return fmt.Errorf("fail task: %w", err)
		}
		run, err := runFor(ctx, q, row)
		if err != nil {
			return err
		}
		tid := audit.UUIDString(row.ID)
		if err := auditEvent(ctx, q, run.OrgID, serverActor, "task.budget_spent", "task/"+tid, EventTaskFailed,
			map[string]any{"taskId": tid, "runId": audit.UUIDString(row.RunID), "status": row.Status,
				"error": spent.Error(), "spentUsd": spent.SpentUSD, "maxUsd": spent.MaxUSD}, now); err != nil {
			return err
		}
		s.log.WarnContext(ctx, "task failed: earlier leases spent its budget", "task_id", tid,
			"run_id", audit.UUIDString(row.RunID), "spent_usd", spent.SpentUSD, "max_usd", spent.MaxUSD)
		return engine.Wake(ctx, q, row.RunID, now)
	})
}
