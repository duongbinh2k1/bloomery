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
	"github.com/duongbinh2k1/bloomery/plugins/secrets-aws/awstest"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-gcp/gcptest"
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

func TestAWSSecretsManager(t *testing.T) {
	key := awstest.Key{ID: "AKIACONFORMANCE", Secret: "conformance-secret"}
	fake := awstest.New("eu-central-1", key)
	t.Cleanup(fake.Close)
	fake.Put("bloomery/single", "single-value")
	fake.Put("bloomery/db", `{"user":"bloomery","password":"p1"}`)
	awstest.UseKey(t, key)
	s, err := secrets.Builtins.New(t.Context(), "aws-secretsmanager", plugin.Config{"region": "eu-central-1", "endpoint": fake.URL}, plugin.Host{})
	require.NoError(t, err)
	Run(t, s, Fixture{Single: "bloomery/single", Multi: "bloomery/db", Missing: "bloomery/nope",
		Rotate: func(_ *testing.T, v string) {
			fake.Put("bloomery/db", `{"user":"bloomery","password":"`+v+`"}`)
		}})
}

func TestGCPSecretManager(t *testing.T) {
	fake := gcptest.New("acme")
	t.Cleanup(fake.Close)
	fake.Add("projects/acme/secrets/single", "single-value")
	fake.Add("projects/acme/secrets/db", `{"user":"bloomery","password":"p1"}`)
	fake.UseCredentialsFile(t)
	s, err := secrets.Builtins.New(t.Context(), "gcp-secretmanager", plugin.Config{"project": "acme", "endpoint": fake.URL}, plugin.Host{})
	require.NoError(t, err)
	Run(t, s, Fixture{Single: "single", Multi: "projects/acme/secrets/db", Missing: "nope",
		Rotate: func(_ *testing.T, v string) {
			fake.Add("projects/acme/secrets/db", `{"user":"bloomery","password":"`+v+`"}`)
		}})
}
