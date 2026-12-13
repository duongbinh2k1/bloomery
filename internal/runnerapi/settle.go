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

// Events of settling a key's gateway usage (ADR 0066, ADR 0069).
const (
	EventTaskUsageSettled   = "dev.bloomery.task.usage_settled"
	EventTaskUsageUnsettled = "dev.bloomery.task.usage_unsettled"
)

const (
	// DefaultSettleInterval is how often the lease upkeep loop
	// (RunLeaseUpkeep) settles usage and revokes the credentials of ended
	// leases.
	DefaultSettleInterval = 15 * time.Second
	// settleGiveUp is how long after its lease ended a key is read; past
	// it the task keeps what it was charged for the key.
	settleGiveUp = 24 * time.Hour
	// settleBatch bounds the keys one step claims.
	settleBatch = 32
)

// settlesAt is when a key whose lease ended at end is read for its final
// usage, or NULL when the gateway's usage is not charged at all.
func settlesAt(gw gateway.Gateway, end time.Time) pgtype.Timestamptz {
	if gw == nil || !gw.Info().AuthoritativeUsage {
		return pgtype.Timestamptz{}
	}
	return ts(end.Add(gw.Info().UsageDelay))
}

// SettleUsage reads the gateway usage of the keys due to settle and
// charges their tasks; it returns how many keys it settled. A failed read
// leaves its key to the next try; one key's failure does not stop the
// others.
func (s *Service) SettleUsage(ctx context.Context) (int, error) {
	gw := s.opts.Gateway
	if gw == nil {
		return 0, nil
	}
	now := s.now()
	retry := max(gw.Info().UsageDelay, DefaultSettleInterval)
	due, err := s.store.Queries().ClaimUnsettledKeys(ctx, db.ClaimUnsettledKeysParams{
		RetryAt: ts(now.Add(retry)), Now: ts(now), MaxKeys: settleBatch})
	if err != nil {
		return 0, fmt.Errorf("claim unsettled keys: %w", err)
	}
	settled := 0
	var errs []error
	for _, k := range due {
		ok, err := s.settle(ctx, gw, k, now)
		if err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", audit.UUIDString(k.TaskID), err))
		}
		if ok {
			settled++
		}
	}
	return settled, errors.Join(errs...)
}

// settle reads one key's usage and charges it; past settleGiveUp it stops
// trying instead. It reports whether the key settled.
func (s *Service) settle(ctx context.Context, gw gateway.Gateway, k db.ClaimUnsettledKeysRow, now time.Time) (bool, error) {
	var u *gateway.Usage
	readErr := errors.New("the gateway's usage is not authoritative")
	if gw.Info().AuthoritativeUsage {
		got, err := gw.Usage(ctx, k.KeyID)
		if err == nil {
			u = &got
		}
		readErr = err
	}
	if u == nil && gw.Info().AuthoritativeUsage && now.Sub(k.EndedAt.Time) < settleGiveUp {
		s.log.WarnContext(ctx, "read gateway usage, will retry", "task_id", audit.UUIDString(k.TaskID),
			"run_id", audit.UUIDString(k.RunID), "error", readErr)
		return false, nil
	}
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, k.RunID); err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		key, err := q.GetUnsettledKeyForUpdate(ctx, k.KeyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another replica settled it
		}
		if err != nil {
			return fmt.Errorf("load gateway key: %w", err)
		}
		if u == nil {
			return s.giveUp(ctx, q, key, k.RunID, readErr, now)
		}
		return s.recordSettled(ctx, q, key, *u, now)
	})
	return err == nil && u != nil, err
}

// recordSettled charges the task the difference between the key's final
// usage and what it was charged for the key, rolls it up, and records it
// when it changed.
func (s *Service) recordSettled(ctx context.Context, q *db.Queries, key db.GatewayKey, u gateway.Usage, now time.Time) error {
	settled, err := usd(u.SpendUSD)
	if err != nil {
		return err
	}
	if err := q.SettleGatewayKey(ctx, db.SettleGatewayKeyParams{ChargedUsd: settled, KeyID: key.KeyID}); err != nil {
		return fmt.Errorf("settle gateway key: %w", err)
	}
	diff, err := signedUSD(u.SpendUSD - float(key.ChargedUsd))
	if err != nil {
		return err
	}
	if diff.Int.Sign() == 0 {
		return nil
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return fmt.Errorf("encode usage: %w", err)
	}
	row, err := q.AddTaskCost(ctx, db.AddTaskCostParams{Diff: diff, LeaseID: key.LeaseID, Usage: raw, ID: key.TaskID})
	if err != nil {
		return fmt.Errorf("add task cost: %w", err)
	}
	if err := rollUpCost(ctx, q, row, diff); err != nil {
		return err
	}
	run, err := runFor(ctx, q, row)
	if err != nil {
		return err
	}
	tid := audit.UUIDString(row.ID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(row.RunID), "leaseId": audit.UUIDString(key.LeaseID),
		"provisionalUsd": float(key.ChargedUsd), "settledUsd": u.SpendUSD}
	if err := auditEvent(ctx, q, run.OrgID, serverActor, "task.usage_settled", "task/"+tid, EventTaskUsageSettled, data, now); err != nil {
		return err
	}
	// The run's budget is checked against what it spent (DESIGN §16.2).
	return engine.Wake(ctx, q, row.RunID, now)
}

// giveUp leaves the task at what it was charged for the key.
func (s *Service) giveUp(ctx context.Context, q *db.Queries, key db.GatewayKey, runID pgtype.UUID, readErr error, now time.Time) error {
	if err := q.StopSettlingGatewayKey(ctx, key.KeyID); err != nil {
		return fmt.Errorf("stop settling gateway key: %w", err)
	}
	run, err := q.GetRun(ctx, runID)
	if err != nil {
		return fmt.Errorf("load run: %w", err)
	}
	tid := audit.UUIDString(key.TaskID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(runID), "leaseId": audit.UUIDString(key.LeaseID),
		"provisionalUsd": float(key.ChargedUsd), "error": readErr.Error()}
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
