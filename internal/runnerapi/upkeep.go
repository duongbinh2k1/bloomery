package runnerapi

import (
	"context"
	"time"
)

// revokeBatch bounds the gateway keys, and the SCM tokens, one upkeep step
// revokes.
const revokeBatch = 64

// RunLeaseUpkeep ends what a lease's credentials can still do once the
// lease has ended, until ctx ends, every interval (DefaultSettleInterval
// when zero): it revokes the gateway keys (ADR 0068) and the SCM tokens
// (ADR 0070) of ended leases and settles the gateway usage of ended leases
// (ADR 0066, 0069). Each part does nothing without its plugin. Several
// replicas may run it: revoking is idempotent and a settle claim moves a
// key's next read forward.
func (s *Service) RunLeaseUpkeep(ctx context.Context, interval time.Duration) {
	if s.opts.Gateway == nil && s.scm == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultSettleInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.upkeep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// upkeep is one step of RunLeaseUpkeep; a part that fails does not stop
// the others.
func (s *Service) upkeep(ctx context.Context) {
	if _, err := s.RevokeEndedLeaseKeys(ctx); err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "revoke gateway keys of ended leases", "error", err)
	}
	if _, err := s.SettleUsage(ctx); err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "settle gateway usage", "error", err)
	}
	if _, err := s.RevokeEndedLeaseSCMTokens(ctx); err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "revoke scm tokens of ended leases", "error", err)
	}
}
