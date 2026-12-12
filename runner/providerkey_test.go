package runner

import (
	"testing"

	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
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
		{name: "empty", key: ProviderKeyConfig{Env: "TEST_EMPTY_KEY"}, err: "TEST_EMPTY_KEY is not set"},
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
}

func TestModelEndpoint(t *testing.T) {
	t.Setenv("TEST_PROVIDER_KEY", "sk-runner")
	lease := func(url, key string) *bloomeryv1.Lease {
		return &bloomeryv1.Lease{Credentials: &bloomeryv1.Credentials{GatewayUrl: url, GatewayKey: key}}
	}
	own := &Runner{cfg: Config{ProviderKey: ProviderKeyConfig{Env: "TEST_PROVIDER_KEY", BaseURL: "https://api.example.com"}}}
	none := &Runner{}

	// A key the server's gateway issued always wins.
	x := &execution{r: own, lease: lease("http://litellm:4000", "vk-task")}
	url, key := x.modelEndpoint()
	require.Equal(t, []string{"http://litellm:4000", "vk-task"}, []string{url, key})

	// Passthrough: the runner's own key and endpoint.
	x = &execution{r: own, lease: lease("", "")}
	url, key = x.modelEndpoint()
	require.Equal(t, []string{"https://api.example.com", "sk-runner"}, []string{url, key})

	x = &execution{r: none, lease: lease("", "")}
	url, key = x.modelEndpoint()
	require.Empty(t, url+key)
}
