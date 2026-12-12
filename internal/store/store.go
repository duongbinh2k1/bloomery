// Package store owns the PostgreSQL connection pool, sqlc queries and
// embedded goose migrations.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Store is the control plane's handle on PostgreSQL.
type Store struct {
	pool    *pgxpool.Pool
	queries *db.Queries
	// listen configures the connections listeners hold: the direct URL
	// when one is set, the pool's otherwise.
	listen *pgx.ConnConfig
}

// Option configures Open.
type Option func(*options)

type options struct{ directURL string }

// WithDirectURL makes listeners connect with directURL, a direct or
// session-mode connection, when the pool's URL goes through a
// transaction-mode pooler such as PgBouncer, which does not deliver
// notifications. Empty keeps the pool's URL.
func WithDirectURL(directURL string) Option {
	return func(o *options) { o.directURL = directURL }
}

// Open connects to databaseURL and verifies the connection.
// The URLs contain credentials: never log them.
func Open(ctx context.Context, databaseURL string, opts ...Option) (*Store, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open store: parse database url: %w", err)
	}
	listen := cfg.ConnConfig
	if o.directURL != "" {
		if listen, err = pgx.ParseConfig(o.directURL); err != nil {
			return nil, fmt.Errorf("open store: parse direct database url: %w", err)
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open store: create pool: %w", err)
	}
	s := &Store{pool: pool, queries: db.New(pool), listen: listen}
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

// ErrNotificationsLost means a listener does not receive notifications
// sent through the pool: it goes through a transaction-mode pooler, or
// reaches another database.
var ErrNotificationsLost = errors.New("notifications sent through the pool do not reach the listener " +
	"(a transaction-mode pooler such as PgBouncer does not deliver them): set database.directUrl " +
	"to a direct or session-mode connection")

// listenProbeTimeout bounds the wait for the listener's own probe.
const listenProbeTimeout = 5 * time.Second

// probePrefix marks the notification a listener sends itself.
const probePrefix = "bloomery-listen-probe:"

// Listen calls fn with the payload of every notification on channel until ctx
// ends. It holds one connection of its own, outside the pool, for the
// duration, made with the direct URL when there is one (WithDirectURL).
// Before returning it sends itself a notification through the pool and
// waits for it, so a listener that would never be woken fails with
// ErrNotificationsLost instead of staying silent.
// It returns after the LISTEN is in place; errors after that end the loop
// and are reported through the returned channel.
func (s *Store) Listen(ctx context.Context, channel string, fn func(payload string)) (<-chan error, error) {
	// A dedicated connection outside the pool: a listener holds its
	// connection for the process lifetime, and taking it from the pool
	// starves small pools (one per replica, MaxConns = max(4, NumCPU)).
	conn, err := pgx.ConnectConfig(ctx, s.listen.Copy())
	if err != nil {
		return nil, fmt.Errorf("listen %s: connect: %w", channel, err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("listen %s: %w", channel, err)
	}
	if err := s.probe(ctx, conn, channel, fn); err != nil {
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
			if !strings.HasPrefix(n.Payload, probePrefix) {
				fn(n.Payload)
			}
		}
	}()
	return done, nil
}

// probe sends a notification through the pool and waits for conn to
// receive it. Notifications that arrive meanwhile go to fn; probes of
// other listeners on the channel are skipped.
func (s *Store) probe(ctx context.Context, conn *pgx.Conn, channel string, fn func(string)) error {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	token := probePrefix + hex.EncodeToString(b[:])
	if _, err := s.pool.Exec(ctx, "SELECT pg_notify($1, $2)", channel, token); err != nil {
		return fmt.Errorf("probe: notify: %w", err)
	}
	wctx, cancel := context.WithTimeout(ctx, listenProbeTimeout)
	defer cancel()
	for {
		n, err := conn.WaitForNotification(wctx)
		switch {
		case err != nil && ctx.Err() == nil && wctx.Err() != nil:
			return ErrNotificationsLost
		case err != nil:
			return fmt.Errorf("probe: %w", err)
		case n.Payload == token:
			return nil
		case !strings.HasPrefix(n.Payload, probePrefix):
			fn(n.Payload)
		}
	}
}
