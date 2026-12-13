package runnerapi

import (
	"context"
	"errors"
	"fmt"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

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
