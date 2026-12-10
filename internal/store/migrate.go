package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver for goose
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migration describes one embedded migration and whether it has been applied.
type Migration struct {
	Version   int64
	Name      string
	Applied   bool
	AppliedAt time.Time
}

// MigrateUp applies all pending migrations and returns the versions it applied.
// A Postgres session lock makes concurrent callers (several server replicas) safe.
func MigrateUp(ctx context.Context, databaseURL string) ([]int64, error) {
	var applied []int64
	err := withMigrator(ctx, databaseURL, func(p *goose.Provider) error {
		results, err := p.Up(ctx)
		if err != nil {
			return fmt.Errorf("apply migrations: %w", err)
		}
		for _, r := range results {
			applied = append(applied, r.Source.Version)
		}
		return nil
	})
	return applied, err
}

// MigrationStatus lists every embedded migration with its applied state.
func MigrationStatus(ctx context.Context, databaseURL string) ([]Migration, error) {
	var out []Migration
	err := withMigrator(ctx, databaseURL, func(p *goose.Provider) error {
		statuses, err := p.Status(ctx)
		if err != nil {
			return fmt.Errorf("read migration status: %w", err)
		}
		for _, s := range statuses {
			out = append(out, Migration{
				Version:   s.Source.Version,
				Name:      s.Source.Path,
				Applied:   s.State == goose.StateApplied,
				AppliedAt: s.AppliedAt,
			})
		}
		return nil
	})
	return out, err
}

// HasPendingMigrations reports whether any embedded migration is not yet applied.
func HasPendingMigrations(ctx context.Context, databaseURL string) (bool, error) {
	var pending bool
	err := withMigrator(ctx, databaseURL, func(p *goose.Provider) error {
		var err error
		if pending, err = p.HasPending(ctx); err != nil {
			return fmt.Errorf("check pending migrations: %w", err)
		}
		return nil
	})
	return pending, err
}

func withMigrator(ctx context.Context, databaseURL string, fn func(*goose.Provider) error) error {
	sqlDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("migrations: open database: %w", err)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("migrations: connect: %w", err)
	}
	fsys, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("migrations: embedded files: %w", err)
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("migrations: create locker: %w", err)
	}
	// The provider owns sqlDB from here on; Close closes it.
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys, goose.WithSessionLocker(locker))
	if err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("migrations: create provider: %w", err)
	}
	fnErr := fn(p)
	if err := p.Close(); err != nil && fnErr == nil {
		return fmt.Errorf("migrations: close: %w", err)
	}
	return fnErr
}
