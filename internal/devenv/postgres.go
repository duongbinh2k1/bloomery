// Package devenv runs local dependencies for `bloomery dev` and tests,
// starting with an embedded PostgreSQL (DESIGN §5, ADR 0009).
package devenv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/gofrs/flock"
)

// pgVersion is the minimum PostgreSQL version Bloomery supports.
var pgVersion = embeddedpostgres.V16

const (
	pgDatabase     = "bloomery"
	pgUser         = "bloomery"
	pgStartTimeout = 2 * time.Minute
	passwordBytes  = 24
	// pg_ctl status exit code meaning "no server running".
	pgCtlNotRunning = 3
)

// PostgresOptions configures an embedded PostgreSQL instance.
type PostgresOptions struct {
	// Dir holds data, runtime files, the generated password and the server log.
	// Reusing the same Dir keeps the data between starts.
	Dir string
	// Port to listen on (localhost only). Zero picks a free port.
	Port int
	// BinariesDir holds the extracted PostgreSQL binaries, shared between
	// instances. Empty means <user cache dir>/bloomery/postgres/<version>.
	BinariesDir string
}

// Postgres is a running embedded PostgreSQL instance.
type Postgres struct {
	db      *embeddedpostgres.EmbeddedPostgres
	url     string
	log     *os.File
	port    int
	dirLock *flock.Flock
}

// StartPostgres starts PostgreSQL 16 (the minimum supported version) under opts.Dir.
//
// Only one instance may use a Dir at a time; this is enforced with a lock that
// the OS releases if the process dies. A server left running on Dir by a
// process that died (e.g. kill -9) is stopped before starting.
func StartPostgres(ctx context.Context, opts PostgresOptions) (*Postgres, error) {
	if opts.Dir == "" {
		return nil, errors.New("start postgres: Dir is required")
	}
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("start postgres: resolve dir: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("start postgres: create dir: %w", err)
	}
	dirLock := flock.New(filepath.Join(dir, "instance.lock"))
	locked, err := dirLock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("start postgres: lock %s: %w", dir, err)
	}
	if !locked {
		return nil, fmt.Errorf("start postgres: %s is in use by another bloomery process", dir)
	}

	pg, err := start(ctx, dir, opts)
	if err != nil {
		_ = dirLock.Unlock()
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	pg.dirLock = dirLock
	return pg, nil
}

func start(ctx context.Context, dir string, opts PostgresOptions) (*Postgres, error) {
	password, err := loadOrCreatePassword(filepath.Join(dir, "password"))
	if err != nil {
		return nil, err
	}
	binDir, err := binariesDir(opts.BinariesDir)
	if err != nil {
		return nil, err
	}
	dataDir := filepath.Join(dir, "data")
	if err := stopOrphan(ctx, binDir, dataDir); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "postgres.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}

	cfg := embeddedpostgres.DefaultConfig().
		Version(pgVersion).
		Database(pgDatabase).
		Username(pgUser).
		Password(password).
		DataPath(dataDir).
		RuntimePath(filepath.Join(dir, "runtime")).
		BinariesPath(binDir).
		Logger(logFile).
		StartTimeout(pgStartTimeout)
	db, port, err := startOnPort(ctx, cfg, binDir, opts.Port, freePort)
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("%w (log: %s)", err, logFile.Name())
	}

	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(pgUser, password),
		Host:     net.JoinHostPort("localhost", strconv.Itoa(port)),
		Path:     pgDatabase,
		RawQuery: "sslmode=disable",
	}
	return &Postgres{db: db, url: u.String(), log: logFile, port: port}, nil
}

// URL returns the connection URL. It contains the password: do not log it.
func (p *Postgres) URL() string { return p.url }

// Port returns the port PostgreSQL listens on.
func (p *Postgres) Port() int { return p.port }

// Stop shuts PostgreSQL down and releases Dir. Data in Dir is kept.
func (p *Postgres) Stop() error {
	var errs []error
	if err := p.db.Stop(); err != nil {
		errs = append(errs, fmt.Errorf("stop postgres: %w", err))
	}
	if err := p.log.Close(); err != nil {
		errs = append(errs, fmt.Errorf("stop postgres: close log: %w", err))
	}
	if err := p.dirLock.Unlock(); err != nil {
		errs = append(errs, fmt.Errorf("stop postgres: unlock dir: %w", err))
	}
	return errors.Join(errs...)
}

// stopOrphan stops a server still running on dataDir. The caller holds the
// Dir lock, so such a server belongs to a process that died without stopping it.
func stopOrphan(ctx context.Context, binDir, dataDir string) error {
	if _, err := os.Stat(filepath.Join(dataDir, "postmaster.pid")); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	pgCtl := filepath.Join(binDir, "bin", "pg_ctl")
	if err := exec.CommandContext(ctx, pgCtl, "status", "-D", dataDir).Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == pgCtlNotRunning {
			return nil // stale pid file only; postgres replaces it on start
		}
		return fmt.Errorf("check for orphaned postgres: %w", err)
	}
	out, err := exec.CommandContext(ctx, pgCtl, "stop", "-D", dataDir, "-m", "fast", "-w").CombinedOutput()
	if err != nil {
		return fmt.Errorf("stop orphaned postgres: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startSerialized serializes starts across processes: the binaries are extracted
// into a shared directory on first use, and `go test` runs packages in
// parallel processes that would otherwise extract into it concurrently.
func startSerialized(db *embeddedpostgres.EmbeddedPostgres, binDir string) error {
	lock := flock.New(binDir + ".lock")
	if err := lock.Lock(); err != nil {
		return fmt.Errorf("lock binaries dir: %w", err)
	}
	startErr := db.Start()
	if err := lock.Unlock(); err != nil && startErr == nil {
		return fmt.Errorf("unlock binaries dir: %w", err)
	}
	return startErr
}

func binariesDir(dir string) (string, error) {
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("locate user cache dir: %w", err)
		}
		dir = filepath.Join(cache, "bloomery", "postgres", string(pgVersion))
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", fmt.Errorf("create binaries dir: %w", err)
	}
	return dir, nil
}

func loadOrCreatePassword(path string) (string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // path is inside the dev data dir
	if err == nil {
		pw := strings.TrimSpace(string(b))
		if pw == "" {
			return "", fmt.Errorf("password file %s is empty", path)
		}
		return pw, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read password: %w", err)
	}
	raw := make([]byte, passwordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate password: %w", err)
	}
	pw := hex.EncodeToString(raw)
	if err := os.WriteFile(path, []byte(pw+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write password: %w", err)
	}
	return pw, nil
}

// portPickAttempts bounds how often a picked free port is replaced when
// another process takes it before PostgreSQL binds it.
const portPickAttempts = 5

// startOnPort starts PostgreSQL on port, or on a free port when port is
// zero. A free port can be taken between picking and binding it (parallel
// tests start many instances), so a picked port that turns out busy is
// replaced; a port the caller chose is not.
func startOnPort(ctx context.Context, cfg embeddedpostgres.Config, binDir string, port int, pickPort func(context.Context) (int, error)) (*embeddedpostgres.EmbeddedPostgres, int, error) {
	pick := port == 0
	for attempt := 1; ; attempt++ {
		if pick {
			p, err := pickPort(ctx)
			if err != nil {
				return nil, 0, err
			}
			port = p
		}
		db := embeddedpostgres.NewDatabase(cfg.Port(uint32(port))) //nolint:gosec // port comes from freePort or the caller, always in range
		err := startSerialized(db, binDir)
		if err == nil {
			return db, port, nil
		}
		if !pick || attempt == portPickAttempts || !portTaken(err) {
			return nil, 0, err
		}
	}
}

// portTaken reports embedded-postgres's refusal to start on a busy port;
// it has no sentinel error for it.
func portTaken(err error) bool {
	return strings.Contains(err.Error(), "process already listening on port")
}

func freePort(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find free port: %w", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		return 0, fmt.Errorf("find free port: %w", err)
	}
	return port, nil
}
