//go:build integration

package store

import (
	"context"
	neturl "net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
)

func TestMigrateUpAppliesInitAndIsIdempotent(t *testing.T) {
	url := pgtest.Start(t)
	ctx := t.Context()

	pending, err := HasPendingMigrations(ctx, url)
	require.NoError(t, err)
	require.True(t, pending)

	applied, err := MigrateUp(ctx, url)
	require.NoError(t, err)
	require.Contains(t, applied, int64(1))

	again, err := MigrateUp(ctx, url)
	require.NoError(t, err)
	require.Empty(t, again)

	pending, err = HasPendingMigrations(ctx, url)
	require.NoError(t, err)
	require.False(t, pending)

	statuses, err := MigrationStatus(ctx, url)
	require.NoError(t, err)
	require.NotEmpty(t, statuses)
	for _, s := range statuses {
		require.Truef(t, s.Applied, "migration %d (%s) not applied", s.Version, s.Name)
	}
}

func TestMigrateUpConcurrentReplicas(t *testing.T) {
	url := pgtest.Start(t)

	const replicas = 4
	var wg sync.WaitGroup
	errs := make([]error, replicas)
	for i := range replicas {
		wg.Go(func() { _, errs[i] = MigrateUp(t.Context(), url) })
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	pending, err := HasPendingMigrations(t.Context(), url)
	require.NoError(t, err)
	require.False(t, pending)
}

func TestInitSchemaTables(t *testing.T) {
	url := pgtest.Start(t)
	ctx := t.Context()
	_, err := MigrateUp(ctx, url)
	require.NoError(t, err)

	s, err := Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	require.NoError(t, s.Ping(ctx))

	for _, table := range []string{
		"resources", "resource_revisions", "audit_log", "outbox",
		"runs", "node_instances", "tasks", "approvals", "signals", "run_wakeups",
		"artifacts", "attestations", "idempotency_keys",
	} {
		var exists bool
		err := s.pool.QueryRow(ctx, "SELECT to_regclass('public.' || $1) IS NOT NULL", table).Scan(&exists)
		require.NoError(t, err)
		require.Truef(t, exists, "table %s missing", table)
	}

	// (kind, scope, name) is unique (DESIGN §6.2).
	insert := `INSERT INTO resources (kind, scope, name, spec) VALUES ('Workflow', 'project/p', 'w', '{}')`
	_, err = s.pool.Exec(ctx, insert)
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, insert)
	require.ErrorContains(t, err, "resources_kind_scope_name_key")

	// Audit hashes must be sha256-sized.
	_, err = s.pool.Exec(ctx, `INSERT INTO audit_log (org_id, actor, action, target, hash)
		VALUES (gen_random_uuid(), 'a', 'apply', 't', '\x00')`)
	require.ErrorContains(t, err, "audit_log_hash_check")

	// A node activation (run, node, visit, item) is unique even when item_index
	// is NULL (DESIGN §9.3: no duplicate execution).
	var resID, revID string
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT id FROM resources LIMIT 1`).Scan(&resID))
	require.NoError(t, s.pool.QueryRow(ctx, `INSERT INTO resource_revisions (resource_id, generation, spec, created_by)
		VALUES ($1, 1, '{}', 't') RETURNING id`, resID).Scan(&revID))
	var runID string
	require.NoError(t, s.pool.QueryRow(ctx, `INSERT INTO runs (org_id, project_id, project, workflow, workflow_rev_id,
		snapshot, status, triggered_by, branch, created_at)
		VALUES (gen_random_uuid(), $1, 'p', 'w', $2, '{}', 'pending', 'a', 'b', now()) RETURNING id`, resID, revID).Scan(&runID))
	node := `INSERT INTO node_instances (run_id, node_key, visit, type, status, triggered_by, ready_at)
		VALUES ($1, 'a', 1, 'gate', 'ready', 'a', now())`
	_, err = s.pool.Exec(ctx, node, runID)
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, node, runID)
	require.ErrorContains(t, err, "node_instances_activation_key")
}

func TestOpenFailsOnUnreachableDatabase(t *testing.T) {
	_, err := Open(t.Context(), "postgres://bloomery:x@127.0.0.1:1/bloomery?sslmode=disable&connect_timeout=2")
	require.Error(t, err)
	require.NotContains(t, err.Error(), ":x@", "error must not leak the password")
}

// TestListenersDoNotStarveThePool: listeners use their own connections, so
// a one-connection pool still serves queries while several are listening
// (one engine replica each in tests; a small container in production).
func TestListenersDoNotStarveThePool(t *testing.T) {
	url := pgtest.Start(t)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	st, err := Open(t.Context(), url+sep+"pool_max_conns=1")
	require.NoError(t, err)
	t.Cleanup(st.Close)
	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan string, 1)
	var dones []<-chan error
	for range 3 {
		done, err := st.Listen(ctx, "bloomery_test", func(p string) {
			select {
			case got <- p:
			default:
			}
		})
		require.NoError(t, err)
		dones = append(dones, done)
	}
	qctx, qcancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer qcancel()
	_, err = st.pool.Exec(qctx, "SELECT pg_notify('bloomery_test', 'hi')")
	require.NoError(t, err)
	select {
	case p := <-got:
		require.Equal(t, "hi", p)
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
	cancel()
	for _, d := range dones {
		require.NoError(t, <-d)
	}
}

// A listener that cannot receive what the pool notifies fails at start
// instead of staying silent; here it reaches another database, as a
// listener behind a transaction-mode pooler would never be woken.
func TestListenDetectsLostNotifications(t *testing.T) {
	url := pgtest.Start(t)
	ctx := t.Context()
	st, err := Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	_, err = st.pool.Exec(ctx, "CREATE DATABASE elsewhere")
	require.NoError(t, err)
	u, err := neturl.Parse(url)
	require.NoError(t, err)
	u.Path = "/elsewhere"
	other := u.String()

	lost, err := Open(ctx, url, WithDirectURL(other))
	require.NoError(t, err)
	t.Cleanup(lost.Close)
	require.Equal(t, "elsewhere", lost.listen.Database)
	_, err = lost.Listen(ctx, "bloomery_test", func(string) {})
	require.ErrorIs(t, err, ErrNotificationsLost)
	require.ErrorContains(t, err, "database.directUrl")

	// The same pool with a direct URL to its own database listens fine.
	direct, err := Open(ctx, url, WithDirectURL(url))
	require.NoError(t, err)
	t.Cleanup(direct.Close)
	got := make(chan string, 1)
	cctx, cancel := context.WithCancel(ctx)
	done, err := direct.Listen(cctx, "bloomery_test", func(p string) { got <- p })
	require.NoError(t, err)
	_, err = direct.pool.Exec(ctx, "SELECT pg_notify('bloomery_test', 'hi')")
	require.NoError(t, err)
	require.Equal(t, "hi", <-got, "the listener's own probe is not passed on")
	cancel()
	require.NoError(t, <-done)
}
