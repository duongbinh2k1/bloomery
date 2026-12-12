package secrets

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-vault/vaulttest"
)

func TestFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	write("single", "single-value\n")
	write("db/app.json", `{"user":"bloomery","password":"p1"}`)
	s, err := secrets.Builtins.New(t.Context(), "file", plugin.Config{"dir": dir}, plugin.Host{})
	require.NoError(t, err)
	Run(t, s, Fixture{Single: "single", Multi: "db/app.json", Missing: "nope",
		Rotate: func(t *testing.T, v string) {
			time.Sleep(10 * time.Millisecond) // a new modification time
			write("db/app.json", `{"user":"bloomery","password":"`+v+`"}`)
		}})
}

func TestVault(t *testing.T) {
	fake := vaulttest.New("root-token")
	t.Cleanup(fake.Close)
	fake.PutKV2("bloomery/single", map[string]any{"value": "single-value"})
	fake.PutKV2("bloomery/db", map[string]any{"user": "bloomery", "password": "p1"})
	t.Setenv("CONFORMANCE_VAULT_TOKEN", "root-token")
	s, err := secrets.Builtins.New(t.Context(), "vault", plugin.Config{"address": fake.URL,
		"auth": map[string]any{"token": map[string]any{"env": "CONFORMANCE_VAULT_TOKEN"}}}, plugin.Host{})
	require.NoError(t, err)
	Run(t, s, Fixture{Single: "secret/data/bloomery/single", Multi: "secret/data/bloomery/db", Missing: "secret/data/nope",
		Rotate: func(_ *testing.T, v string) {
			fake.PutKV2("bloomery/db", map[string]any{"user": "bloomery", "password": v})
		}})
}
