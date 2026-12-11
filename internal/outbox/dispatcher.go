package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
)

// Dispatcher defaults (DESIGN §21).
const (
	DefaultPollInterval = time.Second
	DefaultRetryBase    = 30 * time.Second
	DefaultRetryMax     = time.Hour
	DefaultRetryFor     = 24 * time.Hour
	DefaultJitter       = 0.2
	DefaultSource       = "/bloomery"
	batchSize           = 64
	maxErrorLen         = 500
)

// Sink is a configured event sink with its type filter.
type Sink struct {
	// Name identifies the sink in webhook_deliveries; unique per server.
	Name string
	// Types are path.Match patterns; empty means every event.
	Types []string
	Sink  events.Sink
}

// Retry is the backoff for failed deliveries: attempt n waits
// min(Base·2^(n−1), Max), scaled by a random factor in [1−Jitter, 1+Jitter],
// and the dispatcher gives up once an attempt would start more than For
// after the event.
type Retry struct {
	Base, Max, For time.Duration
	Jitter         float64
}

// Delay is the wait after the n-th failed attempt (n ≥ 1), before jitter.
func (r Retry) Delay(n int) time.Duration {
	d := r.Base
	for i := 1; i < n && d < r.Max; i++ {
		d *= 2
	}
	return min(d, r.Max)
}

// Options tune the dispatcher; zero values take the defaults. Set Jitter
// to a negative value for none.
type Options struct {
	PollInterval time.Duration
	Retry        Retry
	// Source is the CloudEvents source of every event.
	Source string
	Log    *slog.Logger
	Now    func() time.Time
}

// Dispatcher moves outbox rows to sinks.
type Dispatcher struct {
	st    *store.Store
	sinks map[string]Sink
	order []string
	opts  Options
	rand  func() float64
}

// NewDispatcher checks the sinks and fills in defaults.
func NewDispatcher(st *store.Store, sinks []Sink, opts Options) (*Dispatcher, error) {
	d := &Dispatcher{st: st, sinks: map[string]Sink{}, rand: rand.Float64}
	for _, s := range sinks {
		if s.Name == "" || s.Sink == nil {
			return nil, errors.New("event sink: name and plugin are required")
		}
		if _, dup := d.sinks[s.Name]; dup {
			return nil, fmt.Errorf("event sink %q: name used twice", s.Name)
		}
		d.sinks[s.Name] = s
		d.order = append(d.order, s.Name)
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultPollInterval
	}
	r := &opts.Retry
	if r.Base <= 0 {
		r.Base = DefaultRetryBase
	}
	if r.Max <= 0 {
		r.Max = DefaultRetryMax
	}
	if r.For <= 0 {
		r.For = DefaultRetryFor
	}
	switch {
	case r.Jitter == 0:
		r.Jitter = DefaultJitter
	case r.Jitter < 0:
		r.Jitter = 0
	}
	if opts.Source == "" {
		opts.Source = DefaultSource
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	d.opts = opts
	return d, nil
}

// Run dispatches until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.opts.PollInterval)
	defer t.Stop()
	for {
		for {
			n, err := d.Step(ctx)
			if err != nil && ctx.Err() == nil {
				d.opts.Log.ErrorContext(ctx, "event dispatch", "error", err)
			}
			if err != nil || n == 0 {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step fans new outbox rows out to deliveries and attempts the due
// deliveries once. It returns how much it did.
func (d *Dispatcher) Step(ctx context.Context) (int, error) {
	fanned, err := d.fanOut(ctx)
	if err != nil {
		return 0, err
	}
	delivered, err := d.deliverDue(ctx)
	return fanned + delivered, err
}

func (d *Dispatcher) fanOut(ctx context.Context) (int, error) {
	n := 0
	err := d.st.InTx(ctx, func(q *db.Queries) error {
		rows, err := q.ClaimOutbox(ctx, batchSize)
		if err != nil {
			return fmt.Errorf("claim outbox: %w", err)
		}
		now := ts(d.opts.Now())
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			for _, name := range d.order {
				if !events.Matches(d.sinks[name].Types, r.EventType) {
					continue
				}
				if err := q.InsertDelivery(ctx, db.InsertDeliveryParams{OutboxID: r.ID, Sink: name, Now: now}); err != nil {
					return fmt.Errorf("insert delivery: %w", err)
				}
			}
			ids = append(ids, r.ID)
		}
		n = len(ids)
		if n == 0 {
			return nil
		}
		if err := q.MarkOutboxDispatched(ctx, db.MarkOutboxDispatchedParams{Now: now, Ids: ids}); err != nil {
			return fmt.Errorf("mark dispatched: %w", err)
		}
		return nil
	})
	return n, err
}

// attemptLease bounds how long a claimed delivery stays hidden from other
// dispatchers; a crash mid-attempt retries after it.
const attemptLease = 2 * time.Minute

func (d *Dispatcher) deliverDue(ctx context.Context) (int, error) {
	now := d.opts.Now()
	rows, err := d.st.Queries().ClaimDeliveries(ctx, db.ClaimDeliveriesParams{
		LeaseUntil: ts(now.Add(attemptLease)), Now: ts(now), Max: batchSize})
	if err != nil {
		return 0, fmt.Errorf("claim deliveries: %w", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, len(rows))
	for i, r := range rows {
		wg.Go(func() { errs[i] = d.attempt(ctx, r) })
	}
	wg.Wait()
	return len(rows), errors.Join(errs...)
}

func (d *Dispatcher) attempt(ctx context.Context, r db.ClaimDeliveriesRow) error {
	id := strconv.FormatInt(r.ID, 10)
	sink, ok := d.sinks[r.Sink]
	var err error
	if !ok {
		err = fmt.Errorf("sink %q is no longer configured: %w", r.Sink, events.ErrPermanent)
	} else {
		data := json.RawMessage(r.Payload)
		e := events.Event{ID: strconv.FormatInt(r.OutboxID, 10), Source: d.opts.Source, Type: r.EventType,
			Subject: r.Subject, Time: r.EventTime.Time, Data: data}
		err = sink.Sink.Deliver(ctx, id, e)
	}
	now := d.opts.Now()
	if err == nil {
		if err := d.st.Queries().RecordDeliverySuccess(ctx, db.RecordDeliverySuccessParams{Now: ts(now), ID: r.ID}); err != nil {
			return fmt.Errorf("record delivery %s: %w", id, err)
		}
		return nil
	}
	next := pgtype.Timestamptz{}
	if !errors.Is(err, events.ErrPermanent) {
		at := now.Add(d.backoff(int(r.Attempts) + 1))
		if at.Sub(r.CreatedAt.Time) <= d.opts.Retry.For {
			next = ts(at)
		}
	}
	msg := err.Error()
	if len(msg) > maxErrorLen {
		msg = msg[:maxErrorLen]
	}
	d.opts.Log.WarnContext(ctx, "event delivery failed", "delivery_id", id, "sink", r.Sink, "event_type", r.EventType,
		"attempt", r.Attempts+1, "retry", next.Valid, "error", msg)
	if err := d.st.Queries().RecordDeliveryFailure(ctx, db.RecordDeliveryFailureParams{Now: ts(now),
		Error: pgtype.Text{String: msg, Valid: true}, NextAttemptAt: next, ID: r.ID}); err != nil {
		return fmt.Errorf("record delivery %s: %w", id, err)
	}
	return nil
}

// backoff is Delay(n) with jitter.
func (d *Dispatcher) backoff(n int) time.Duration {
	base := d.opts.Retry.Delay(n)
	j := d.opts.Retry.Jitter
	if j == 0 {
		return base
	}
	return time.Duration(float64(base) * (1 - j + 2*j*d.rand()))
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
