package runnerapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// Events of settling a task's gateway usage (ADR 0066).
const (
	EventTaskUsageSettled   = "dev.bloomery.task.usage_settled"
	EventTaskUsageUnsettled = "dev.bloomery.task.usage_unsettled"
)

const (
	// DefaultSettleInterval is how often the settler looks for tasks due
	// to settle.
	DefaultSettleInterval = 15 * time.Second
	// settleGiveUp is how long after completion the settler keeps trying;
	// past it the task keeps its provisional cost.
	settleGiveUp = 24 * time.Hour
	// settleBatch bounds the tasks one step claims.
	settleBatch = 32
)

// RunSettler settles completed tasks' gateway usage until ctx ends (ADR
// 0066), every interval (DefaultSettleInterval when zero). Several
// replicas may run it: a claim moves a task's next read forward, so each
// read is made by one replica.
func (s *Service) RunSettler(ctx context.Context, interval time.Duration) {
	if s.opts.Gateway == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultSettleInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.SettleUsage(ctx); err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "settle gateway usage", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SettleUsage reads the gateway usage of the tasks due to settle again
// and records it; it returns how many it settled. A failed read leaves
// its task to the next try; one task's failure does not stop the others.
func (s *Service) SettleUsage(ctx context.Context) (int, error) {
	gw := s.opts.Gateway
	if gw == nil {
		return 0, nil
	}
	now := s.now()
	retry := max(gw.Info().UsageDelay, DefaultSettleInterval)
	due, err := s.store.Queries().ClaimUnsettledTasks(ctx, db.ClaimUnsettledTasksParams{
		RetryAt: ts(now.Add(retry)), Now: ts(now), MaxTasks: settleBatch})
	if err != nil {
		return 0, fmt.Errorf("claim unsettled tasks: %w", err)
	}
	settled := 0
	var errs []error
	for _, t := range due {
		ok, err := s.settle(ctx, gw, t, now)
		if err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", audit.UUIDString(t.ID), err))
		}
		if ok {
			settled++
		}
	}
	return settled, errors.Join(errs...)
}

// settle reads one task's usage and records it; past settleGiveUp it stops
// trying instead. It reports whether the task settled.
func (s *Service) settle(ctx context.Context, gw gateway.Gateway, t db.ClaimUnsettledTasksRow, now time.Time) (bool, error) {
	var u *gateway.Usage
	var readErr error
	if t.GatewayKeyID.Valid {
		got, err := gw.Usage(ctx, t.GatewayKeyID.String)
		if err == nil {
			u = &got
		}
		readErr = err
	} else {
		readErr = errors.New("task has no gateway key")
	}
	if readErr != nil && now.Sub(t.FinishedAt.Time) < settleGiveUp {
		s.log.WarnContext(ctx, "read gateway usage, will retry", "task_id", audit.UUIDString(t.ID),
			"run_id", audit.UUIDString(t.RunID), "error", readErr)
		return false, nil
	}
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, t.RunID); err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		row, err := q.GetUnsettledTaskForUpdate(ctx, t.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another replica settled it
		}
		if err != nil {
			return fmt.Errorf("load task: %w", err)
		}
		if u == nil {
			return s.giveUp(ctx, q, row, readErr, now)
		}
		return s.recordSettled(ctx, q, row, *u, now)
	})
	return err == nil && u != nil, err
}

// recordSettled sets the task's cost to the gateway's final figure and
// rolls the difference up, with audit and event when it changed.
func (s *Service) recordSettled(ctx context.Context, q *db.Queries, row db.Task, u gateway.Usage, now time.Time) error {
	settled, err := usd(u.SpendUSD)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return fmt.Errorf("encode usage: %w", err)
	}
	diff, err := q.SettleTaskUsage(ctx, db.SettleTaskUsageParams{CostUsd: settled, Usage: raw, ID: row.ID})
	if err != nil {
		return fmt.Errorf("settle task usage: %w", err)
	}
	if !diff.Valid || diff.Int.Sign() == 0 {
		return nil
	}
	if err := rollUpCost(ctx, q, row, diff); err != nil {
		return err
	}
	run, err := runFor(ctx, q, row)
	if err != nil {
		return err
	}
	tid := audit.UUIDString(row.ID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(row.RunID),
		"provisionalUsd": float(row.CostUsd), "settledUsd": float(settled)}
	if err := auditEvent(ctx, q, run.OrgID, serverActor, "task.usage_settled", "task/"+tid, EventTaskUsageSettled, data, now); err != nil {
		return err
	}
	// The run's budget is checked against what it spent (DESIGN §16.2).
	return engine.Wake(ctx, q, row.RunID, now)
}

// giveUp leaves the task at its provisional cost.
func (s *Service) giveUp(ctx context.Context, q *db.Queries, row db.Task, readErr error, now time.Time) error {
	if err := q.StopSettlingTaskUsage(ctx, row.ID); err != nil {
		return fmt.Errorf("stop settling task usage: %w", err)
	}
	run, err := runFor(ctx, q, row)
	if err != nil {
		return err
	}
	tid := audit.UUIDString(row.ID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(row.RunID),
		"provisionalUsd": float(row.CostUsd), "error": readErr.Error()}
	return auditEvent(ctx, q, run.OrgID, serverActor, "task.usage_unsettled", "task/"+tid, EventTaskUsageUnsettled, data, now)
}

// float is n for audit data; NULL is zero.
func float(n pgtype.Numeric) float64 {
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}
