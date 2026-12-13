//go:build integration

package runs

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/retention"
)

// An idempotency key deduplicates until the retention job forgets it
// (ADR 0071); a retry after that is a new request.
func TestIdempotencyKeyRetention(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	pruner := retention.New(f.st, retention.Options{})
	first, err := f.svc.StartRun(ctx, "olga", "start-1", "other", "w", nil)
	require.NoError(t, err)

	res, err := pruner.Prune(ctx)
	require.NoError(t, err)
	require.Zero(t, res.IdempotencyKeys, "a young key is kept")
	again, err := f.svc.StartRun(ctx, "olga", "start-1", "other", "w", nil)
	require.NoError(t, err)
	require.Equal(t, first.State.Run.ID, again.State.Run.ID, "the kept key still deduplicates")

	conn, err := pgx.Connect(ctx, f.url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `UPDATE idempotency_keys SET created_at = now() - make_interval(secs => $1)`,
		(retention.DefaultIdempotencyKeys + time.Minute).Seconds())
	require.NoError(t, err)
	res, err = pruner.Prune(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.IdempotencyKeys, "a key past its TTL is deleted")

	later, err := f.svc.StartRun(ctx, "olga", "start-1", "other", "w", nil)
	require.NoError(t, err)
	require.NotEqual(t, first.State.Run.ID, later.State.Run.ID, "a forgotten key starts a new run")
	rows, _, err := f.svc.ListRuns(ctx, "olga", "other", "", 0, nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)
}
