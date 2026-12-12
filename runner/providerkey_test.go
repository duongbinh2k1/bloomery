package runner

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

func TestProviderKeyConfig(t *testing.T) {
	t.Setenv("TEST_PROVIDER_KEY", "sk-test")
	t.Setenv("TEST_EMPTY_KEY", "")
	for _, tc := range []struct {
		name string
		key  ProviderKeyConfig
		err  string
	}{
		{name: "unset"},
		{name: "env", key: ProviderKeyConfig{Env: "TEST_PROVIDER_KEY"}},
		{name: "env and url", key: ProviderKeyConfig{Env: "TEST_PROVIDER_KEY", BaseURL: "https://api.example.com"}},
		{name: "url alone", key: ProviderKeyConfig{BaseURL: "https://api.example.com"}, err: "needs providerKey.env"},
		{name: "bad name", key: ProviderKeyConfig{Env: "sk-live-123"}, err: "is not an environment variable name"},
		{name: "bad url", key: ProviderKeyConfig{Env: "TEST_PROVIDER_KEY", BaseURL: "api.example.com"}, err: "not an http(s) URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := baseConfig(t.TempDir())
			c.ProviderKey = tc.key
			_, err := c.withDefaults()
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
			require.NotContains(t, err.Error(), "sk-test", "the key never appears in errors")
		})
	}
	c := baseConfig(t.TempDir())
	c.ProviderKey = ProviderKeyConfig{Env: "TEST_EMPTY_KEY"}
	_, err := New(t.Context(), c, nil)
	require.ErrorIs(t, err, plugin.ErrSecretNotSet, "a provider key that is not set stops the runner at start-up")
	require.ErrorContains(t, err, "TEST_EMPTY_KEY")
}

func TestModelEndpoint(t *testing.T) {
	t.Setenv("TEST_PROVIDER_KEY", "sk-runner")
	lease := func(url, key string) *bloomeryv1.Lease {
		return &bloomeryv1.Lease{Credentials: &bloomeryv1.Credentials{GatewayUrl: url, GatewayKey: key}}
	}
	own := &Runner{cfg: Config{ProviderKey: ProviderKeyConfig{Env: "TEST_PROVIDER_KEY", BaseURL: "https://api.example.com"}}}
	none := &Runner{}

	// A key the server's gateway issued always wins.
	endpoint := func(x *execution) []string {
		key, err := x.modelKey(t.Context())
		require.NoError(t, err)
		return []string{x.modelURL(), key}
	}
	x := &execution{r: own, lease: lease("http://litellm:4000", "vk-task")}
	require.Equal(t, []string{"http://litellm:4000", "vk-task"}, endpoint(x))

	// Passthrough: the runner's own key and endpoint.
	x = &execution{r: own, lease: lease("", "")}
	require.Equal(t, []string{"https://api.example.com", "sk-runner"}, endpoint(x))

	x = &execution{r: none, lease: lease("", "")}
	require.Equal(t, []string{"", ""}, endpoint(x))

	// A key rotated in the store is used by the next task.
	rotating := mapSecrets{"TEST_PROVIDER_KEY": "sk-old"}
	own.host = plugin.Host{Secrets: rotating}
	x = &execution{r: own, lease: lease("", "")}
	require.Equal(t, "sk-old", endpoint(x)[1])
	rotating["TEST_PROVIDER_KEY"] = "sk-new"
	require.Equal(t, "sk-new", endpoint(x)[1])
}

// mapSecrets is a secret store in a map.
type mapSecrets map[string]string

func (m mapSecrets) Secret(_ context.Context, name string) (string, error) {
	if v, ok := m[name]; ok {
		return v, nil
	}
	return "", plugin.ErrSecretNotSet
}
