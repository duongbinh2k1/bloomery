//go:build integration

package devenv

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func execSQL(t *testing.T, url, sql string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(context.Background())) }()
	_, err = conn.Exec(t.Context(), sql)
	require.NoError(t, err)
}

func TestStartPostgresKeepsDataAcrossRestarts(t *testing.T) {
	dir := t.TempDir()

	pg, err := StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	execSQL(t, pg.URL(), "CREATE TABLE marker (id int)")
	require.NoError(t, pg.Stop())

	pg, err = StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })
	execSQL(t, pg.URL(), "INSERT INTO marker VALUES (1)")
}

func TestStartPostgresPasswordFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	pg, err := StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })

	info, err := os.Stat(filepath.Join(dir, "password"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestStartPostgresRejectsSecondInstanceOnSameDir(t *testing.T) {
	dir := t.TempDir()
	pg, err := StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })

	_, err = StartPostgres(t.Context(), PostgresOptions{Dir: dir})

	require.ErrorContains(t, err, "in use by another bloomery process")
}

// A process killed with SIGKILL leaves its postgres running and releases the
// dir lock (the OS drops flocks of dead processes). The next start must
// stop the orphan instead of failing.
func TestStartPostgresStopsOrphanAfterOwnerDied(t *testing.T) {
	dir := t.TempDir()
	orphan, err := StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	require.NoError(t, orphan.dirLock.Unlock()) // simulate the owner dying
	require.NoError(t, orphan.log.Close())

	pg, err := StartPostgres(t.Context(), PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })
	execSQL(t, pg.URL(), "SELECT 1")
}
