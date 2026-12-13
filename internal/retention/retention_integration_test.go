//go:build integration

package retention

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
)

const day = 24 * time.Hour

type fx struct {
	st   *store.Store
	conn *pgx.Conn
}

func setup(t *testing.T) fx {
	t.Helper()
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return fx{st: st, conn: conn}
}

// ago is a database timestamp d before now; a negative d is NULL.
func ago(d time.Duration) any {
	if d < 0 {
		return nil
	}
	return d.Seconds()
}

// event inserts an outbox row created and, unless dispatched is negative,
// dispatched that long ago.
func (f fx) event(t *testing.T, name string, dispatched time.Duration) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.conn.QueryRow(t.Context(), `
		INSERT INTO outbox (event_type, subject, payload, created_at, dispatched_at)
		VALUES ('dev.bloomery.test', $1, '{}', now() - interval '60 days',
			CASE WHEN $2::float8 IS NULL THEN NULL ELSE now() - make_interval(secs => $2::float8) END)
		RETURNING id`, name, ago(dispatched)).Scan(&id))
	return id
}

// delivery inserts a delivery of event to sink in status, finished that
// long ago (pending deliveries have no finish).
func (f fx) delivery(t *testing.T, event int64, sink, status string, finished time.Duration) int64 {
	t.Helper()
	if status == "pending" {
		finished = -1
	}
	var id int64
	require.NoError(t, f.conn.QueryRow(t.Context(), `
		INSERT INTO webhook_deliveries (outbox_id, sink, status, attempts, next_attempt_at, created_at, finished_at)
		VALUES ($1, $2, $3, 1, now(), now() - interval '60 days',
			CASE WHEN $4::float8 IS NULL THEN NULL ELSE now() - make_interval(secs => $4::float8) END)
		RETURNING id`, event, sink, status, ago(finished)).Scan(&id))
	return id
}

func (f fx) key(t *testing.T, key string, age time.Duration) {
	t.Helper()
	_, err := f.conn.Exec(t.Context(), `
		INSERT INTO idempotency_keys (actor, method, key, request_hash, response, created_at)
		VALUES ('alice', 'StartRun', $1, decode(repeat('00', 32), 'hex'), '"x"', now() - make_interval(secs => $2::float8))`,
		key, age.Seconds())
	require.NoError(t, err)
}

func (f fx) ids(t *testing.T, query string) []int64 {
	t.Helper()
	rows, err := f.conn.Query(t.Context(), query)
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

func (f fx) keys(t *testing.T) []string {
	t.Helper()
	rows, err := f.conn.Query(t.Context(), `SELECT key FROM idempotency_keys ORDER BY key`)
	require.NoError(t, err)
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return keys
}

func TestPruneEvents(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	old, young := DefaultEvents+day, DefaultEvents-day

	bare := f.event(t, "old, no deliveries", old)
	delivered := f.event(t, "old, delivered", old)
	f.delivery(t, delivered, "a", "succeeded", old)
	gaveUp := f.event(t, "old, given up", old)
	f.delivery(t, gaveUp, "a", "failed", old)
	retrying := f.event(t, "old, pending retry", old)
	pending := f.delivery(t, retrying, "a", "pending", 0)
	mixed := f.event(t, "old, one sink done, one pending", old)
	f.delivery(t, mixed, "a", "succeeded", old)
	mixedPending := f.delivery(t, mixed, "b", "pending", 0)
	recentFailure := f.event(t, "old, failed recently", old)
	recentFailed := f.delivery(t, recentFailure, "a", "failed", young)
	undispatched := f.event(t, "never dispatched", -1)
	recent := f.event(t, "dispatched recently", young)

	var auditBefore int
	require.NoError(t, f.conn.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&auditBefore))

	res, err := New(f.st, Options{}).Prune(ctx)
	require.NoError(t, err)

	require.Equal(t, Result{Deliveries: 3, Outbox: 3}, res)
	require.ElementsMatch(t, []int64{retrying, mixed, recentFailure, undispatched, recent},
		f.ids(t, `SELECT id FROM outbox`), "kept: undispatched, recent, and events with deliveries left")
	require.ElementsMatch(t, []int64{pending, mixedPending, recentFailed},
		f.ids(t, `SELECT id FROM webhook_deliveries`), "kept: pending retries and recent failures")
	require.NotContains(t, f.ids(t, `SELECT id FROM outbox`), bare)

	var auditAfter int
	require.NoError(t, f.conn.QueryRow(ctx, `SELECT count(*) FROM audit_log`).Scan(&auditAfter))
	require.Equal(t, auditBefore, auditAfter, "the audit log is never pruned")

	res, err = New(f.st, Options{}).Prune(ctx)
	require.NoError(t, err)
	require.Zero(t, res.Total(), "a second pass finds nothing")
}

func TestPruneIdempotencyKeys(t *testing.T) {
	f := setup(t)
	f.key(t, "expired", DefaultIdempotencyKeys+time.Minute)
	f.key(t, "young", DefaultIdempotencyKeys-time.Hour)

	res, err := New(f.st, Options{}).Prune(t.Context())
	require.NoError(t, err)
	require.Equal(t, Result{IdempotencyKeys: 1}, res)
	require.Equal(t, []string{"young"}, f.keys(t))
}

func TestPruneRetentionOptions(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	e := f.event(t, "ten days", 10*day)
	f.key(t, "ten days", 10*day)

	res, err := New(f.st, Options{Events: -1, IdempotencyKeys: -1}).Prune(ctx)
	require.NoError(t, err)
	require.Zero(t, res.Total(), "negative retention keeps rows forever")

	res, err = New(f.st, Options{Events: 11 * day, IdempotencyKeys: 11 * day}).Prune(ctx)
	require.NoError(t, err)
	require.Zero(t, res.Total(), "rows younger than the configured retention are kept")

	res, err = New(f.st, Options{Events: 9 * day, IdempotencyKeys: 9 * day}).Prune(ctx)
	require.NoError(t, err)
	require.Equal(t, Result{Outbox: 1, IdempotencyKeys: 1}, res)
	require.NotContains(t, f.ids(t, `SELECT id FROM outbox`), e)
}

// seed inserts n old rows of every kind in one statement each.
func (f fx) seed(t *testing.T, n int) {
	t.Helper()
	ctx := t.Context()
	old := (DefaultEvents + day).Seconds()
	_, err := f.conn.Exec(ctx, `
		INSERT INTO outbox (event_type, subject, payload, created_at, dispatched_at)
		SELECT 'dev.bloomery.test', 's' || g, '{}', now() - make_interval(secs => $2::float8), now() - make_interval(secs => $2::float8)
		FROM generate_series(1, $1) g`, n, old)
	require.NoError(t, err)
	_, err = f.conn.Exec(ctx, `
		INSERT INTO webhook_deliveries (outbox_id, sink, status, attempts, next_attempt_at, created_at, finished_at)
		SELECT id, 'a', 'succeeded', 1, now(), created_at, dispatched_at FROM outbox`)
	require.NoError(t, err)
	_, err = f.conn.Exec(ctx, `
		INSERT INTO idempotency_keys (actor, method, key, request_hash, response, created_at)
		SELECT 'alice', 'StartRun', 'k' || g, decode(repeat('00', 32), 'hex'), '"x"', now() - make_interval(secs => $2::float8)
		FROM generate_series(1, $1) g`, n, (DefaultIdempotencyKeys + day).Seconds())
	require.NoError(t, err)
}

func (f fx) remaining(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.conn.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM outbox) + (SELECT count(*) FROM webhook_deliveries) + (SELECT count(*) FROM idempotency_keys)`).Scan(&n))
	return n
}

func TestPruneDrainsInBatches(t *testing.T) {
	f := setup(t)
	const n = 23
	f.seed(t, n)

	// 23 rows in batches of 5: four full batches and a short one per table.
	res, err := New(f.st, Options{BatchSize: 5}).Prune(t.Context())
	require.NoError(t, err)
	require.Equal(t, Result{Deliveries: n, Outbox: n, IdempotencyKeys: n}, res)
	require.Zero(t, f.remaining(t))

	// An exact multiple ends with an empty batch.
	f.seed(t, 10)
	res, err = New(f.st, Options{BatchSize: 5}).Prune(t.Context())
	require.NoError(t, err)
	require.Equal(t, Result{Deliveries: 10, Outbox: 10, IdempotencyKeys: 10}, res)
}

func TestPruneConcurrentReplicas(t *testing.T) {
	f := setup(t)
	const n, replicas = 2000, 4
	f.seed(t, n)

	results := make([]Result, replicas)
	errs := make([]error, replicas)
	var wg sync.WaitGroup
	for i := range replicas {
		wg.Go(func() { results[i], errs[i] = New(f.st, Options{BatchSize: 50}).Prune(context.Background()) })
	}
	wg.Wait()

	var total Result
	for i := range replicas {
		require.NoError(t, errs[i])
		total.Deliveries += results[i].Deliveries
		total.Outbox += results[i].Outbox
		total.IdempotencyKeys += results[i].IdempotencyKeys
	}
	// A replica whose batch came back short (rows locked by another) may
	// stop early; one more pass picks up anything left.
	rest, err := New(f.st, Options{}).Prune(t.Context())
	require.NoError(t, err)
	total.Deliveries += rest.Deliveries
	total.Outbox += rest.Outbox
	total.IdempotencyKeys += rest.IdempotencyKeys
	require.Equal(t, Result{Deliveries: n, Outbox: n, IdempotencyKeys: n}, total, "every row is counted exactly once")
	require.Zero(t, f.remaining(t))
}

func TestRunStopsWithContext(t *testing.T) {
	f := setup(t)
	f.seed(t, 3)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { New(f.st, Options{Interval: time.Hour}).Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return f.remaining(t) == 0 }, 10*time.Second, 20*time.Millisecond,
		"Run prunes at start")
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
}
