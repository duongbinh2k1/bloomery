//go:build integration

package devenv

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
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

// A picked free port another process takes before PostgreSQL binds it is
// replaced; a port the caller chose is not.
func TestStartPostgresReplacesATakenPickedPort(t *testing.T) {
	busy, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "localhost:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = busy.Close() })
	busyPort := busy.Addr().(*net.TCPAddr).Port

	binDir, err := binariesDir("")
	require.NoError(t, err)
	dir := t.TempDir()
	cfg := embeddedpostgres.DefaultConfig().Version(pgVersion).Database(pgDatabase).Username(pgUser).
		Password("pw").DataPath(filepath.Join(dir, "data")).RuntimePath(filepath.Join(dir, "runtime")).
		BinariesPath(binDir).Logger(io.Discard).StartTimeout(pgStartTimeout)

	picks := 0
	pick := func(ctx context.Context) (int, error) {
		picks++
		if picks == 1 {
			return busyPort, nil
		}
		return freePort(ctx)
	}
	db, port, err := startOnPort(t.Context(), cfg, binDir, 0, pick)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Stop()) })
	require.Equal(t, 2, picks)
	require.NotEqual(t, busyPort, port)

	_, _, err = startOnPort(t.Context(), cfg, binDir, busyPort, pick)
	require.ErrorContains(t, err, "already listening")
	require.Equal(t, 2, picks, "a port the caller chose is not replaced")
}
