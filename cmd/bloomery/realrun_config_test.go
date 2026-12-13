package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	gatewaylitellm "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"
)

// The configs examples/real-run ships load as the binary loads them: the
// runners with unknown fields refused, the gateway variant's server with
// a LiteLLM gateway the plugin accepts.
func TestRealRunConfigsLoad(t *testing.T) {
	for _, p := range []string{"../../examples/real-run/runner.yaml", "../../examples/real-run/gateway/runner.yaml", "../../examples/real-run/starters/runner.yaml"} {
		_, err := loadRunnerConfig(p)
		require.NoError(t, err, p)
	}
	gw, err := loadRunnerConfig("../../examples/real-run/gateway/runner.yaml")
	require.NoError(t, err)
	require.Empty(t, gw.ProviderKey.Env, "behind LiteLLM the runner holds no model key")

	env := map[string]string{"BLOOMERY_DATABASE_URL": "postgres://u@127.0.0.1:1/db"}
	cfg, err := server.ResolveConfig("../../examples/real-run/gateway/server.yaml", func(k string) string { return env[k] }, server.Overrides{})
	require.NoError(t, err)
	require.Equal(t, gatewaylitellm.Name, cfg.Gateway.Plugin)
	st, err := server.ResolveConfig("../../examples/real-run/starters/server.yaml", func(k string) string { return env[k] }, server.Overrides{})
	require.NoError(t, err)
	require.Equal(t, gatewaylitellm.Name, st.Gateway.Plugin)
	t.Setenv(gatewaylitellm.DefaultMasterKeyEnv, "test")
	_, err = gateway.Builtins.New(t.Context(), cfg.Gateway.Plugin, plugin.Config(cfg.Gateway.Config), plugin.Host{})
	require.NoError(t, err)
}

// examples/real-run/cli/runner.yaml carries the four example profiles
// unchanged, so the profiles that were checked are the ones it runs.
func TestRealRunCLIRunnerMatchesProfiles(t *testing.T) {
	cfg, err := loadRunnerConfig("../../examples/real-run/cli/runner.yaml")
	require.NoError(t, err)
	require.Empty(t, cfg.ProviderKey.Env, "behind LiteLLM the runner holds no model key")
	require.Equal(t, []string{"codex", "gemini", "opencode", "aider"}, cfg.Harnesses)
	for _, name := range cfg.Harnesses {
		profile, err := loadRunnerConfig("../../examples/harnesses/" + name + ".yaml")
		require.NoError(t, err, name)
		require.Equal(t, "cli", cfg.HarnessPlugins[name], name)
		require.Equal(t, profile.HarnessConfig[name], cfg.HarnessConfig[name], name)
	}
}
