package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/scim"
	"github.com/duongbinh2k1/bloomery/internal/secrets"
)

func TestResolveConfig(t *testing.T) {
	writeFile := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "server.yaml")
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	tests := []struct {
		name    string
		file    string // empty: no config file
		env     map[string]string
		flags   Overrides
		want    Config
		wantErr string
	}{
		{
			name: "file only, default listen",
			file: "database: {url: postgres://file}\nauth: {usersFile: /etc/u.yaml}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{UsersFile: "/etc/u.yaml"}},
		},
		{
			name: "env overrides file",
			file: "listen: ':9000'\ndatabase: {url: postgres://file}\nauth: {disabled: true}\n",
			env:  map[string]string{EnvDatabaseURL: "postgres://env"},
			want: Config{Listen: ":9000", Database: DatabaseConfig{URL: "postgres://env"}, Auth: AuthConfig{Disabled: true}},
		},
		{
			name:  "flags override env and file",
			file:  "listen: ':9000'\ndatabase: {url: postgres://file}\n",
			env:   map[string]string{EnvDatabaseURL: "postgres://env"},
			flags: Overrides{Listen: "127.0.0.1:1", DatabaseURL: "postgres://flag", UsersFile: "u.yaml"},
			want:  Config{Listen: "127.0.0.1:1", Database: DatabaseConfig{URL: "postgres://flag"}, Auth: AuthConfig{UsersFile: "u.yaml"}},
		},
		{
			name: "direct url for the listener, from file and env",
			file: "database: {url: postgres://pgbouncer, directUrl: postgres://file-direct}\nauth: {disabled: true}\n",
			env:  map[string]string{EnvDatabaseDirectURL: "postgres://env-direct"},
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://pgbouncer", DirectURL: "postgres://env-direct"},
				Auth: AuthConfig{Disabled: true}},
		},
		{
			name:  "no file, env only",
			env:   map[string]string{EnvDatabaseURL: "postgres://env"},
			flags: Overrides{NoAuth: true},
			want:  Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://env"}, Auth: AuthConfig{Disabled: true}},
		},
		{
			name: "secret stores",
			file: "database: {url: postgres://file}\nauth: {disabled: true}\nsecrets:\n  refresh: 2m\n  stores: {vault: {plugin: vault, config: {address: 'https://vault:8200'}}}\n  values: {GITHUB_TOKEN: {store: vault, path: secret/data/github, key: token}}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{Disabled: true},
				Secrets: secrets.Config{Refresh: 2 * time.Minute,
					Stores: map[string]secrets.StoreConfig{"vault": {Plugin: "vault", Config: map[string]any{"address": "https://vault:8200"}}},
					Values: map[string]secrets.Ref{"GITHUB_TOKEN": {Store: "vault", Path: "secret/data/github", Key: "token"}}}},
		},
		{
			name: "plugin configs pass through",
			file: "database: {url: postgres://file}\nauth: {disabled: true}\nscm: {local: {baseDir: /srv/git}}\nartifactStore: {plugin: fs, config: {dir: /var/a}}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{Disabled: true},
				SCM:           map[string]map[string]any{"local": {"baseDir": "/srv/git"}},
				ArtifactStore: PluginConfig{Plugin: "fs", Config: map[string]any{"dir": "/var/a"}}},
		},
		{
			name:    "missing database url",
			file:    "listen: ':9000'\n",
			wantErr: "database url is required",
		},
		{
			name:    "publicURL must be an absolute http(s) URL",
			file:    "database: {url: postgres://file}\nauth: {disabled: true}\npublicURL: bloomery.example.com\n",
			wantErr: "publicURL",
		},
		{
			name:    "unknown key is rejected, not ignored",
			file:    "database: {url: postgres://file}\nplugin: {}\n",
			wantErr: "field plugin not found",
		},
		{
			name:    "auth must be configured",
			file:    "\n",
			env:     map[string]string{EnvDatabaseURL: "postgres://env"},
			wantErr: "authentication is not configured",
		},
		{
			name: "oidc alone configures auth",
			file: "database: {url: postgres://file}\nauth: {oidc: {issuer: 'https://idp', clientId: ui, redirectUrl: 'https://b/auth/callback', groupsClaim: groups, groupsMaxAge: 8h}, tokenLogin: true, sessionTTL: 2h}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{
				OIDC: &authn.OIDCConfig{Issuer: "https://idp", ClientID: "ui", RedirectURL: "https://b/auth/callback",
					GroupsClaim: "groups", GroupsMaxAge: 8 * time.Hour},
				TokenLogin: true, SessionTTL: 2 * time.Hour}},
		},
		{
			name:    "oidc and disabled conflict",
			file:    "database: {url: postgres://file}\nauth: {oidc: {issuer: x}, disabled: true}\n",
			wantErr: "mutually exclusive",
		},
		{
			name: "scim with oidc",
			file: "database: {url: postgres://file}\nauth: {oidc: {issuer: x}, scim: {tokenEnv: IDP_SCIM}}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{
				OIDC: &authn.OIDCConfig{Issuer: "x"}, SCIM: &scim.Config{TokenEnv: "IDP_SCIM"}}},
		},
		{
			name:    "scim needs authentication",
			file:    "database: {url: postgres://file}\nauth: {disabled: true, scim: {}}\n",
			wantErr: "auth.scim needs authentication",
		},
		{
			name: "retention unset keeps zero values for the defaults",
			file: "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{Disabled: true}},
		},
		{
			name: "retention durations",
			file: "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {events: 2160h, idempotencyKeys: 24h}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{Disabled: true},
				Retention: RetentionConfig{Events: 2160 * time.Hour, IdempotencyKeys: 24 * time.Hour}},
		},
		{
			name: "negative retention keeps forever",
			file: "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {events: -1s, idempotencyKeys: -1h}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}, Auth: AuthConfig{Disabled: true},
				Retention: RetentionConfig{Events: -time.Second, IdempotencyKeys: -time.Hour}},
		},
		{
			name:    "events retention below the minimum",
			file:    "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {events: 30m}\n",
			wantErr: "retention.events 30m0s must be at least 24h0m0s",
		},
		{
			name:    "idempotency key retention below the minimum",
			file:    "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {idempotencyKeys: 23h59m}\n",
			wantErr: "retention.idempotencyKeys 23h59m0s must be at least 24h0m0s",
		},
		{
			name:    "retention must be a duration",
			file:    "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {events: 30}\n",
			wantErr: "parse",
		},
		{
			name:    "unknown retention key is rejected",
			file:    "database: {url: postgres://file}\nauth: {disabled: true}\nretention: {auditLog: 24h}\n",
			wantErr: "field auditLog not found",
		},
		{
			name:    "auth file and disabled conflict",
			env:     map[string]string{EnvDatabaseURL: "postgres://env"},
			flags:   Overrides{UsersFile: "u.yaml", NoAuth: true},
			wantErr: "mutually exclusive",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := ""
			if tt.file != "" {
				path = writeFile(t, tt.file)
			}

			got, err := ResolveConfig(path, env(tt.env), tt.flags)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			want := tt.want
			if want.SCM == nil {
				want.SCM = map[string]map[string]any{"local": {}}
			}
			if want.Signer.Plugin == "" {
				want.Signer = DefaultSigner(DefaultServerKey)
			}
			if want.Gateway.Plugin == "" {
				want.Gateway = PluginConfig{Plugin: "passthrough"}
			}
			if want.ArtifactStore.Plugin == "" {
				want.ArtifactStore = PluginConfig{Plugin: "fs", Config: map[string]any{"dir": DefaultArtifactDir}}
			}
			require.Equal(t, want, got)
		})
	}
}

func TestResolveConfigMissingFile(t *testing.T) {
	_, err := ResolveConfig(filepath.Join(t.TempDir(), "nope.yaml"), func(string) string { return "" }, Overrides{})
	require.ErrorContains(t, err, "open config")
}
