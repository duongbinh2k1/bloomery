package vault

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
	"github.com/duongbinh2k1/bloomery/plugins/secrets-vault/vaulttest"
)

func TestKubernetesLoginAndRelogin(t *testing.T) {
	fake := vaulttest.New("")
	t.Cleanup(fake.Close)
	fake.Namespace = "admin/team"
	fake.KubernetesRole, fake.KubernetesJWT = "bloomery", "sa-jwt"
	fake.PutKV2("app", map[string]any{"token": "ghp_1"})
	jwt := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(jwt, []byte("sa-jwt\n"), 0o600))

	s, err := New(t.Context(), Config{Address: fake.URL, Namespace: "admin/team",
		Auth: Auth{Kubernetes: &KubernetesAuth{Role: "bloomery", JWTFile: jwt}}}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, 1, fake.Logins())
	got, err := s.Get(t.Context(), "secret/data/app", "token")
	require.NoError(t, err)
	require.Equal(t, "ghp_1", got.Value)
	require.Equal(t, "1", got.Version)
	require.Equal(t, 1, fake.Logins(), "the login token is reused")

	fake.RevokeLogins()
	got, err = s.Get(t.Context(), "secret/data/app", "token")
	require.NoError(t, err, "a refused token is replaced by a new login")
	require.Equal(t, "ghp_1", got.Value)
	require.Equal(t, 2, fake.Logins())

	_, err = New(t.Context(), Config{Address: fake.URL, Auth: Auth{Kubernetes: &KubernetesAuth{Role: "bloomery", JWTFile: jwt}}}, plugin.Host{})
	require.ErrorIs(t, err, secrets.ErrForbidden, "a missing namespace is refused")
}

func TestLoginExpires(t *testing.T) {
	fake := vaulttest.New("")
	t.Cleanup(fake.Close)
	fake.RoleID, fake.SecretID, fake.LoginTTL = "role-1", "secret-1", 10*time.Minute
	fake.PutKV1("app", map[string]any{"password": "p"})
	t.Setenv("T_APPROLE_SECRET", "secret-1")
	now := time.Now()
	s, err := newStore(t.Context(), Config{Address: fake.URL, Auth: Auth{AppRole: &AppRoleAuth{RoleID: "role-1", SecretIDEnv: "T_APPROLE_SECRET"}}},
		plugin.Host{}, func() time.Time { return now })
	require.NoError(t, err)
	got, err := s.Get(t.Context(), "kv/app", "")
	require.NoError(t, err)
	require.Equal(t, "p", got.Value, "a single field needs no key")
	require.True(t, got.ExpiresAt.IsZero(), "KV v1's ttl is advisory, not a lease")
	now = now.Add(9*time.Minute + 30*time.Second)
	_, err = s.Get(t.Context(), "kv/app", "")
	require.NoError(t, err)
	require.Equal(t, 2, fake.Logins(), "logs in again before the token expires")

	t.Setenv("T_APPROLE_SECRET", "wrong")
	_, err = newStore(t.Context(), Config{Address: fake.URL, Auth: Auth{AppRole: &AppRoleAuth{RoleID: "role-1", SecretIDEnv: "T_APPROLE_SECRET"}}},
		plugin.Host{}, time.Now)
	require.ErrorContains(t, err, "invalid credentials")
}

func TestDynamicSecretHasALease(t *testing.T) {
	fake := vaulttest.New("root")
	t.Cleanup(fake.Close)
	t.Setenv("VAULT_TOKEN", "root")
	now := time.Now()
	s, err := newStore(t.Context(), Config{Address: fake.URL}, plugin.Host{}, func() time.Time { return now })
	require.NoError(t, err)
	a, err := s.Get(t.Context(), "database/creds/app", "password")
	require.NoError(t, err)
	require.Equal(t, now.Add(time.Hour), a.ExpiresAt)
	b, err := s.Get(t.Context(), "database/creds/app", "password")
	require.NoError(t, err)
	require.NotEqual(t, a.Value, b.Value, "each read issues new credentials")
	_, err = s.Get(t.Context(), "database/creds/app", "")
	require.ErrorContains(t, err, "holds 2 fields: name one with key")
}

func TestConfigAndPaths(t *testing.T) {
	fake := vaulttest.New("root")
	t.Cleanup(fake.Close)
	t.Setenv("T_ROOT", "root")
	t.Setenv("T_NONE", "")
	host := plugin.Host{}
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{"address", Config{Address: "vault:8200"}, "http(s) URL"},
		{"two auths", Config{Address: fake.URL, Auth: Auth{Token: &TokenAuth{Env: "T_ROOT"}, AppRole: &AppRoleAuth{}}}, "set one of"},
		{"no role", Config{Address: fake.URL, Auth: Auth{Kubernetes: &KubernetesAuth{}}}, "role is required"},
		{"token unset", Config{Address: fake.URL, Auth: Auth{Token: &TokenAuth{Env: "T_NONE"}}}, "T_NONE"},
		{"token both", Config{Address: fake.URL, Auth: Auth{Token: &TokenAuth{Env: "T_ROOT", File: "x"}}}, "env or file"},
		{"bad ca", Config{Address: fake.URL, CACert: "/nonexistent"}, "caCert"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(t.Context(), tc.cfg, host)
			require.ErrorContains(t, err, tc.want)
		})
	}
	s, err := New(t.Context(), Config{Address: fake.URL, Auth: Auth{Token: &TokenAuth{Env: "T_ROOT"}}}, host)
	require.NoError(t, err)
	for _, p := range []string{"", "secret/../sys/raw", "secret/data/x?list=true"} {
		_, err := s.Get(t.Context(), p, "")
		require.ErrorContains(t, err, "not a logical path", p)
	}
	_, err = s.Get(t.Context(), "secret/data/missing", "")
	require.ErrorIs(t, err, secrets.ErrNotFound)
}
