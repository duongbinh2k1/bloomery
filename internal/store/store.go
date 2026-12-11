// Package store owns the PostgreSQL connection pool, sqlc queries and
// embedded goose migrations.
package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Store is the control plane's handle on PostgreSQL.
type Store struct {
	pool    *pgxpool.Pool
	queries *db.Queries
}

// Open connects to databaseURL and verifies the connection.
// The URL contains credentials: never log it.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open store: parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open store: create pool: %w", err)
	}
	s := &Store{pool: pool, queries: db.New(pool)}
	if err := s.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("open store: %w", err)
	}
	return s, nil
}

// Ping round-trips a query to check that the database answers.
func (s *Store) Ping(ctx context.Context) error {
	if _, err := s.queries.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// Close releases all pooled connections.
func (s *Store) Close() { s.pool.Close() }

// Queries returns queries that run outside a transaction.
func (s *Store) Queries() *db.Queries { return s.queries }

// InTx runs fn in one transaction: committed when fn returns nil, rolled
// back otherwise. State changes, their audit entries and outbox events must
// all go through the same fn (CLAUDE.md, DESIGN §20–21).
func (s *Store) InTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after commit
	if err := fn(s.queries.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// Listen calls fn with the payload of every notification on channel until ctx
// ends. It holds one connection of its own, outside the pool, for the
// duration, so it needs a session-mode connection (not a transaction-mode
// pooler such as pgbouncer).
// It returns after the LISTEN is in place; errors after that end the loop
// and are reported through the returned channel.
func (s *Store) Listen(ctx context.Context, channel string, fn func(payload string)) (<-chan error, error) {
	// A dedicated connection outside the pool: a listener holds its
	// connection for the process lifetime, and taking it from the pool
	// starves small pools (one per replica, MaxConns = max(4, NumCPU)).
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig.Copy())
	if err != nil {
		return nil, fmt.Errorf("listen %s: connect: %w", channel, err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("listen %s: %w", channel, err)
	}
	done := make(chan error, 1)
	go func() {
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		for {
			n, err := conn.WaitForNotification(ctx)
			if err != nil {
				if ctx.Err() != nil {
					done <- nil
				} else {
					done <- fmt.Errorf("listen %s: %w", channel, err)
				}
				return
			}
			fn(n.Payload)
		}
	}()
	return done, nil
}
