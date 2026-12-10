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
	db   *embeddedpostgres.EmbeddedPostgres
	url  string
	log  *os.File
	port int
}

// StartPostgres starts PostgreSQL 16 (the minimum supported version) under opts.Dir.
// The password is generated on first start and stored in Dir/password (0600).
func StartPostgres(opts PostgresOptions) (*Postgres, error) {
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
	password, err := loadOrCreatePassword(filepath.Join(dir, "password"))
	if err != nil {
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	port := opts.Port
	if port == 0 {
		if port, err = freePort(); err != nil {
			return nil, fmt.Errorf("start postgres: %w", err)
		}
	}
	binDir, err := binariesDir(opts.BinariesDir)
	if err != nil {
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "postgres.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("start postgres: open log: %w", err)
	}

	cfg := embeddedpostgres.DefaultConfig().
		Version(pgVersion).
		Port(uint32(port)). //nolint:gosec // port comes from freePort or the caller, always in range
		Database(pgDatabase).
		Username(pgUser).
		Password(password).
		DataPath(filepath.Join(dir, "data")).
		RuntimePath(filepath.Join(dir, "runtime")).
		BinariesPath(binDir).
		Logger(logFile).
		StartTimeout(pgStartTimeout)
	db := embeddedpostgres.NewDatabase(cfg)
	if err := startLocked(db, binDir); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start postgres (log: %s): %w", logFile.Name(), err)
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

// Stop shuts PostgreSQL down. Data in Dir is kept.
func (p *Postgres) Stop() error {
	stopErr := p.db.Stop()
	closeErr := p.log.Close()
	if stopErr != nil {
		return fmt.Errorf("stop postgres: %w", stopErr)
	}
	if closeErr != nil {
		return fmt.Errorf("stop postgres: close log: %w", closeErr)
	}
	return nil
}

// startLocked serializes starts across processes: the binaries are extracted
// into a shared directory on first use, and `go test` runs packages in
// parallel processes that would otherwise extract into it concurrently.
func startLocked(db *embeddedpostgres.EmbeddedPostgres, binDir string) error {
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
	b, err := os.ReadFile(path)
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

func freePort() (int, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find free port: %w", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		return 0, fmt.Errorf("find free port: %w", err)
	}
	return port, nil
}
