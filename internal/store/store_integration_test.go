//go:build integration

package store

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh/bloomery/internal/devenv/pgtest"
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

	for _, table := range []string{"resources", "resource_revisions", "audit_log", "outbox"} {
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
}

func TestOpenFailsOnUnreachableDatabase(t *testing.T) {
	_, err := Open(t.Context(), "postgres://bloomery:x@127.0.0.1:1/bloomery?sslmode=disable&connect_timeout=2")
	require.Error(t, err)
	require.NotContains(t, err.Error(), ":x@", "error must not leak the password")
}
