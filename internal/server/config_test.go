package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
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
			name:  "no file, env only",
			env:   map[string]string{EnvDatabaseURL: "postgres://env"},
			flags: Overrides{NoAuth: true},
			want:  Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://env"}, Auth: AuthConfig{Disabled: true}},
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
			name:    "unknown key is rejected, not ignored",
			file:    "database: {url: postgres://file}\neventSinks: []\n",
			wantErr: "field eventSinks not found",
		},
		{
			name:    "auth must be configured",
			file:    "\n",
			env:     map[string]string{EnvDatabaseURL: "postgres://env"},
			wantErr: "authentication is not configured",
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
