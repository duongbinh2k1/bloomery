package runnerapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// revokeBatch bounds the keys one upkeep step revokes.
const revokeBatch = 64

// RunGatewayUpkeep revokes the keys of ended leases (ADR 0068) and settles
// completed tasks' usage (ADR 0066) until ctx ends, every interval
// (DefaultSettleInterval when zero). Several replicas may run it: revoking
// is idempotent and a settle claim moves a task's next read forward.
func (s *Service) RunGatewayUpkeep(ctx context.Context, interval time.Duration) {
	if s.opts.Gateway == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultSettleInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.RevokeEndedLeaseKeys(ctx); err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "revoke gateway keys of ended leases", "error", err)
		}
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

// RevokeEndedLeaseKeys revokes the unexpired keys whose task no longer
// holds their lease: it was requeued, cancelled, failed as lost or leased
// again (ADR 0068). It returns how many it revoked; a failed revoke is
// left to the next step and does not stop the others.
func (s *Service) RevokeEndedLeaseKeys(ctx context.Context) (int, error) {
	gw := s.opts.Gateway
	if gw == nil {
		return 0, nil
	}
	due, err := s.store.Queries().ListEndedLeaseKeys(ctx, db.ListEndedLeaseKeysParams{Now: ts(s.now()), MaxKeys: revokeBatch})
	if err != nil {
		return 0, fmt.Errorf("list keys of ended leases: %w", err)
	}
	revoked := 0
	var errs []error
	for _, k := range due {
		if err := s.revoke(ctx, gw, k.KeyID); err != nil {
			errs = append(errs, fmt.Errorf("task %s: %w", audit.UUIDString(k.TaskID), err))
			continue
		}
		revoked++
		s.log.InfoContext(ctx, "revoked gateway key of an ended lease", "task_id", audit.UUIDString(k.TaskID),
			"run_id", audit.UUIDString(k.RunID))
	}
	return revoked, errors.Join(errs...)
}

// revoke revokes a key at the gateway and records it. A key the gateway
// no longer holds counts as revoked. A key whose lease ended without
// completing is then due to be charged (ADR 0069).
func (s *Service) revoke(ctx context.Context, gw gateway.Gateway, keyID string) error {
	if err := gw.RevokeKey(ctx, keyID); err != nil && !errors.Is(err, gateway.ErrUnknownKey) {
		return fmt.Errorf("revoke gateway key: %w", err)
	}
	now := s.now()
	if err := s.store.Queries().MarkGatewayKeyRevoked(ctx, db.MarkGatewayKeyRevokedParams{KeyID: keyID, Now: ts(now),
		SettlesAt: settlesAt(gw, now)}); err != nil {
		return fmt.Errorf("record revoked gateway key: %w", err)
	}
	return nil
}
