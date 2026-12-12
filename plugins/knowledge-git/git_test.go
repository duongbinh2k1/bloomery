package git

import (
	"encoding/base64"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
)

func TestConfig(t *testing.T) {
	ctx := t.Context()
	for _, bad := range []Config{
		{},
		{AllowedURLs: []string{"https://git.example.com/docs"}},           // no trailing slash
		{AllowedURLs: []string{"ssh://git.example.com/docs/"}},            // scheme
		{AllowedURLs: []string{"https://u:p@git.example.com/docs/"}},      // credentials
		{AllowedURLs: []string{"https://git.example.com/"}, Timeout: "x"}, // timeout
		{AllowedURLs: []string{"https://git.example.com/"}, TokenEnv: "KNOWLEDGE_GIT_UNSET"},
	} {
		_, err := New(ctx, bad, plugin.Host{})
		require.Error(t, err, "%+v", bad)
	}
}

func TestValidate(t *testing.T) {
	k, err := New(t.Context(), Config{AllowedURLs: []string{"https://git.example.com/docs/"}, CacheDir: t.TempDir()}, plugin.Host{})
	require.NoError(t, err)
	require.NoError(t, k.Validate(plugin.Config{"url": "https://git.example.com/docs/handbook.git", "ref": "release/1.2"}))
	for _, bad := range []plugin.Config{
		{"url": "https://git.example.com/docs-evil/x.git"},
		{"url": "https://git.example.com/docs/"},
		{"url": "https://git.example.com/docs/../secret.git"},
		{"url": "https://evil.example.com/docs/x.git"},
		{"url": "https://git.example.com/docs/x.git", "ref": "--upload-pack=sh"},
		{"url": "https://git.example.com/docs/x.git", "paths": []any{"["}},
		{"url": "https://git.example.com/docs/x.git", "webURL": "javascript:alert(1)"},
		{"url": "https://git.example.com/docs/x.git", "token": "x"},
	} {
		require.ErrorIs(t, k.Validate(bad), knowledge.ErrInvalidSource, "%v", bad)
	}
}

func TestEnvSendsTokenAsHeaderWithoutRedirects(t *testing.T) {
	t.Setenv("KNOWLEDGE_GIT_TOKEN", "s3cret")
	k, err := New(t.Context(), Config{AllowedURLs: []string{"https://git.example.com/docs/"}, TokenEnv: "KNOWLEDGE_GIT_TOKEN",
		CacheDir: t.TempDir()}, plugin.Host{})
	require.NoError(t, err)
	env, err := k.env(t.Context())
	require.NoError(t, err)
	require.Contains(t, env, "GIT_ALLOW_PROTOCOL=https")
	require.Contains(t, env, "GIT_CONFIG_VALUE_0=false", "redirects would carry the header elsewhere")
	require.Contains(t, env, "GIT_CONFIG_VALUE_1=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("bloomery:s3cret")))
	require.Contains(t, env, "HOME="+k.cfg.CacheDir, "no user config")
	require.Contains(t, env, "GIT_CONFIG_GLOBAL="+os.DevNull)
}
