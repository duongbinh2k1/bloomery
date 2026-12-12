//go:build integration

package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/secrets"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	eventswebhook "github.com/duongbinh2k1/bloomery/plugins/events-webhook"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-vault/vaulttest"
)

// A webhook signing secret kept in Vault signs deliveries, and a rotation
// in Vault is used without restarting the server (ADR 0038).
func TestSecretsFromVault(t *testing.T) {
	vault := vaulttest.New("")
	t.Cleanup(vault.Close)
	vault.RoleID, vault.SecretID = "bloomery-server", "approle-secret"
	vault.PutKV2("bloomery/webhook", map[string]any{"signing": "s1"})
	t.Setenv("IT_VAULT_SECRET_ID", "approle-secret")

	var mu sync.Mutex
	verified := map[string]int{} // deliveries by the secret that signed them
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		for _, s := range []string{"s1", "s2"} {
			if eventswebhook.Verify([]byte(s), r.Header.Get(eventswebhook.HeaderSignature), body, time.Now()) == nil {
				mu.Lock()
				verified[s]++
				mu.Unlock()
				return
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(hook.Close)
	count := func(s string) int {
		mu.Lock()
		defer mu.Unlock()
		return verified[s]
	}

	vaultStores := map[string]secrets.StoreConfig{"vault": {Plugin: "vault", Config: map[string]any{"address": vault.URL,
		"auth": map[string]any{"appRole": map[string]any{"roleId": "bloomery-server", "secretIdEnv": "IT_VAULT_SECRET_ID"}}}}}
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.Secrets = secrets.Config{Refresh: time.Second, Stores: vaultStores,
			Values: map[string]secrets.Ref{"HOOK_SECRET": {Store: "vault", Path: "secret/data/bloomery/webhook", Key: "signing"}}}
		sc.EventSinks = []server.EventSinkConfig{{Name: "hook", Plugin: "webhook",
			Config: map[string]any{"url": hook.URL, "secretEnv": "HOOK_SECRET"}, Types: []string{"dev.bloomery.resource.*"}}}
		sc.Events = server.EventsConfig{PollInterval: 20 * time.Millisecond}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	t.Setenv("HOOK_SECRET", "from-the-environment") // a mapped name never falls back to the environment

	mustCLI(t, "apply", "-f", "../../examples/")
	require.Eventually(t, func() bool { return count("s1") > 0 }, 10*time.Second, 50*time.Millisecond)

	vault.PutKV2("bloomery/webhook", map[string]any{"signing": "s2"})
	time.Sleep(1100 * time.Millisecond) // past refresh
	require.Contains(t, mustCLI(t, "events", "redeliver", "1"), "delivery 1 queued")
	require.Eventually(t, func() bool {
		return count("s2") > 0 && regexp.MustCompile(`(?m)^1\s+hook\s.*succeeded\s+2\b`).MatchString(mustCLI(t, "events", "deliveries", "--before", "2"))
	}, 10*time.Second, 50*time.Millisecond, "the redelivery is signed with the rotated secret")
	require.Equal(t, 1, vault.Logins(), "the AppRole token is reused")
}

// A mapped secret that cannot be read stops the server at start-up.
func TestSecretsMissingStopsServer(t *testing.T) {
	vault := vaulttest.New("root")
	t.Cleanup(vault.Close)
	t.Setenv("IT_VAULT_TOKEN", "root")
	dbURL := pgtest.Start(t)
	_, err := store.MigrateUp(t.Context(), dbURL)
	require.NoError(t, err)
	err = runServer(t.Context(), serveConfig{Listen: "127.0.0.1:0", DatabaseURL: dbURL,
		ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": t.TempDir()}},
		Signer:        server.DefaultSigner(filepath.Join(t.TempDir(), "server-key.pem")),
		Secrets: secrets.Config{Stores: map[string]secrets.StoreConfig{"vault": {Plugin: "vault", Config: map[string]any{"address": vault.URL,
			"auth": map[string]any{"token": map[string]any{"env": "IT_VAULT_TOKEN"}}}}},
			Values: map[string]secrets.Ref{"GITHUB_TOKEN": {Store: "vault", Path: "secret/data/missing", Key: "token"}}},
	}, slog.New(slog.DiscardHandler), nil)
	require.ErrorContains(t, err, "secret GITHUB_TOKEN from store vault (secret/data/missing): secrets vault: GET secret/data/missing")
	require.ErrorContains(t, err, "not found")
}
