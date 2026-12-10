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

func exec(t *testing.T, url, sql string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(context.Background())) }()
	_, err = conn.Exec(t.Context(), sql)
	require.NoError(t, err)
}

func TestStartPostgresKeepsDataAcrossRestarts(t *testing.T) {
	dir := t.TempDir()

	pg, err := StartPostgres(PostgresOptions{Dir: dir})
	require.NoError(t, err)
	exec(t, pg.URL(), "CREATE TABLE marker (id int)")
	require.NoError(t, pg.Stop())

	pg, err = StartPostgres(PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })
	exec(t, pg.URL(), "INSERT INTO marker VALUES (1)")
}

func TestStartPostgresPasswordFileIsPrivate(t *testing.T) {
	dir := t.TempDir()
	pg, err := StartPostgres(PostgresOptions{Dir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Stop()) })

	info, err := os.Stat(filepath.Join(dir, "password"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
