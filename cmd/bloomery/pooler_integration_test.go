//go:build integration

package main

import (
	"context"
	"log/slog"
	neturl "net/url"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
)

// A server whose engine listener would never be woken (here it reaches
// another database, as behind a transaction-mode pooler) exits with that
// error instead of serving requests no engine acts on (DESIGN §9.2).
func TestServerExitsWhenListenerLosesNotifications(t *testing.T) {
	dbURL := pgtest.Start(t)
	ctx := t.Context()
	_, err := store.MigrateUp(ctx, dbURL)
	require.NoError(t, err)
	conn, err := pgx.Connect(ctx, dbURL)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE DATABASE elsewhere")
	require.NoError(t, err)
	require.NoError(t, conn.Close(context.Background()))
	u, err := neturl.Parse(dbURL)
	require.NoError(t, err)
	u.Path = "/elsewhere"

	listening := false
	err = runServer(ctx, serveConfig{Listen: "127.0.0.1:0", DatabaseURL: dbURL, DirectDatabaseURL: u.String(),
		ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": t.TempDir()}},
		Signer:        server.DefaultSigner(filepath.Join(t.TempDir(), "server-key.pem")),
	}, slog.New(slog.DiscardHandler), func(string) { listening = true })
	require.ErrorIs(t, err, store.ErrNotificationsLost)
	require.True(t, listening, "the server had started serving")
}
