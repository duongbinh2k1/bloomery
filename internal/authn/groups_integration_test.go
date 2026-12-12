//go:build integration

package authn

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
)

// ADR 0043: a sign-in replaces the user's groups from that source; only a
// change emits an event, and expired memberships do not count.
func TestSyncGroups(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	c := NewCredentials(st, 0)
	c.now = func() time.Time { return now }
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	events := func() int {
		var n int
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE event_type = $1", EventGroupsSynced).Scan(&n))
		return n
	}

	_, err = c.SyncGroups(ctx, "ana", GroupSourceOIDC, []string{"a", "b"}, now.Add(time.Hour))
	require.NoError(t, err)
	_, err = c.SyncGroups(ctx, "ana", GroupSourceOIDC, []string{"a", "b"}, now.Add(2*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, events(), "the same groups again extend them without an event")
	_, err = c.SyncGroups(ctx, "ana", GroupSourceOIDC, []string{"b", "c"}, now.Add(2*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 2, events())
	got, err := c.Groups(ctx, "ana")
	require.NoError(t, err)
	require.Equal(t, []string{"b", "c"}, got)

	now = now.Add(3 * time.Hour)
	got, err = c.Groups(ctx, "ana")
	require.NoError(t, err)
	require.Empty(t, got, "expired")

	many := make([]string, MaxGroups+3)
	for i := range many {
		many[i] = time.Duration(i).String()
	}
	dropped, err := c.SyncGroups(ctx, "bo", GroupSourceOIDC, many, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3, dropped)
}
