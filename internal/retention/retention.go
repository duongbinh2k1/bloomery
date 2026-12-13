// Package retention deletes bookkeeping rows that would otherwise grow
// forever (ADR 0071): dispatched outbox rows and finished event deliveries
// past the event retention, and idempotency keys past their TTL. It never
// touches audit_log, undispatched outbox rows or pending deliveries.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Defaults (ADR 0071).
const (
	// DefaultEvents keeps dispatched events and finished deliveries for
	// 30 days, long enough to inspect and redeliver a failure.
	DefaultEvents = 30 * 24 * time.Hour
	// DefaultIdempotencyKeys keeps idempotency keys for 7 days, far past
	// any retry of the request they guard.
	DefaultIdempotencyKeys = 7 * 24 * time.Hour
	// Minimum is the shortest positive retention accepted: the default
	// delivery retry window. A shorter one is likely a typo, and for
	// idempotency keys would turn late retries into duplicate runs.
	Minimum = 24 * time.Hour
	// DefaultInterval is how often a server process prunes.
	DefaultInterval = time.Hour
	// DefaultBatchSize bounds the rows one statement deletes, so no
	// transaction holds many locks or grows large.
	DefaultBatchSize = 1000
)

// Options tune the pruner. A zero retention takes its default; a negative
// one keeps those rows forever.
type Options struct {
	// Events applies to dispatched outbox rows and finished deliveries.
	Events time.Duration
	// IdempotencyKeys applies to idempotency_keys rows.
	IdempotencyKeys time.Duration
	Interval        time.Duration
	BatchSize       int
	Log             *slog.Logger
}

// Result counts the rows one Prune deleted.
type Result struct {
	Deliveries, Outbox, IdempotencyKeys int64
}

// Total is the number of rows deleted.
func (r Result) Total() int64 { return r.Deliveries + r.Outbox + r.IdempotencyKeys }

// Pruner deletes rows past their retention. Several server processes may
// run it at once: each batch skips rows another one has locked.
type Pruner struct {
	st   *store.Store
	opts Options
}

// New fills in the defaults.
func New(st *store.Store, opts Options) *Pruner {
	if opts.Events == 0 {
		opts.Events = DefaultEvents
	}
	if opts.IdempotencyKeys == 0 {
		opts.IdempotencyKeys = DefaultIdempotencyKeys
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &Pruner{st: st, opts: opts}
}

// Run prunes at start and then every interval until ctx ends.
func (p *Pruner) Run(ctx context.Context) {
	t := time.NewTicker(p.opts.Interval)
	defer t.Stop()
	for {
		res, err := p.Prune(ctx)
		if err != nil && ctx.Err() == nil {
			p.opts.Log.ErrorContext(ctx, "retention: prune", "error", err)
		}
		if res.Total() > 0 {
			p.opts.Log.InfoContext(ctx, "retention: pruned rows", "deliveries", res.Deliveries,
				"outbox", res.Outbox, "idempotency_keys", res.IdempotencyKeys)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Prune deletes every row past its retention, in batches, and returns how
// many it deleted (also on error). Ages are measured against the database
// clock. Deliveries go before outbox rows, so an event whose deliveries
// were just deleted goes in the same pass.
func (p *Pruner) Prune(ctx context.Context) (Result, error) {
	var res Result
	now, err := p.st.Queries().DBNow(ctx)
	if err != nil {
		return res, fmt.Errorf("read database clock: %w", err)
	}
	q := p.st.Queries()
	if p.opts.Events > 0 {
		cutoff := ts(now.Time.Add(-p.opts.Events))
		if res.Deliveries, err = p.drain(ctx, "deliveries", func(limit int32) (int64, error) {
			return q.PruneDeliveries(ctx, db.PruneDeliveriesParams{Cutoff: cutoff, Max: limit})
		}); err != nil {
			return res, err
		}
		if res.Outbox, err = p.drain(ctx, "outbox", func(limit int32) (int64, error) {
			return q.PruneOutbox(ctx, db.PruneOutboxParams{Cutoff: cutoff, Max: limit})
		}); err != nil {
			return res, err
		}
	}
	if p.opts.IdempotencyKeys > 0 {
		cutoff := ts(now.Time.Add(-p.opts.IdempotencyKeys))
		if res.IdempotencyKeys, err = p.drain(ctx, "idempotency keys", func(limit int32) (int64, error) {
			return q.PruneIdempotencyKeys(ctx, db.PruneIdempotencyKeysParams{Cutoff: cutoff, Max: limit})
		}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// drain runs one batched delete until a batch comes back short, each
// batch its own statement and transaction.
func (p *Pruner) drain(ctx context.Context, what string, batch func(limit int32) (int64, error)) (int64, error) {
	limit := int32(min(p.opts.BatchSize, math.MaxInt32)) //nolint:gosec // bounded by MaxInt32
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, fmt.Errorf("prune %s: %w", what, err)
		}
		n, err := batch(limit)
		if err != nil {
			return total, fmt.Errorf("prune %s: %w", what, err)
		}
		total += n
		if n < int64(limit) {
			return total, nil
		}
	}
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
