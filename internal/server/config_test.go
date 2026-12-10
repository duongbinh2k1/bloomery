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
			file: "database: {url: postgres://file}\n",
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://file"}},
		},
		{
			name: "env overrides file",
			file: "listen: ':9000'\ndatabase: {url: postgres://file}\n",
			env:  map[string]string{EnvDatabaseURL: "postgres://env"},
			want: Config{Listen: ":9000", Database: DatabaseConfig{URL: "postgres://env"}},
		},
		{
			name:  "flags override env and file",
			file:  "listen: ':9000'\ndatabase: {url: postgres://file}\n",
			env:   map[string]string{EnvDatabaseURL: "postgres://env"},
			flags: Overrides{Listen: "127.0.0.1:1", DatabaseURL: "postgres://flag"},
			want:  Config{Listen: "127.0.0.1:1", Database: DatabaseConfig{URL: "postgres://flag"}},
		},
		{
			name: "no file, env only",
			env:  map[string]string{EnvDatabaseURL: "postgres://env"},
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://env"}},
		},
		{
			name:    "missing database url",
			file:    "listen: ':9000'\n",
			wantErr: "database url is required",
		},
		{
			name:    "unknown key is rejected, not ignored",
			file:    "database: {url: postgres://file}\nsigner: {plugin: file}\n",
			wantErr: "field signer not found",
		},
		{
			name: "empty file",
			file: "\n",
			env:  map[string]string{EnvDatabaseURL: "postgres://env"},
			want: Config{Listen: DefaultListen, Database: DatabaseConfig{URL: "postgres://env"}},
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
			require.Equal(t, tt.want, got)
		})
	}
}

func TestResolveConfigMissingFile(t *testing.T) {
	_, err := ResolveConfig(filepath.Join(t.TempDir(), "nope.yaml"), func(string) string { return "" }, Overrides{})
	require.ErrorContains(t, err, "open config")
}
