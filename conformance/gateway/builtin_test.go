package gateway

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	"github.com/duongbinh2k1/bloomery/plugins/gateway-litellm/litellmtest"
)

func TestBuiltinGateways(t *testing.T) {
	fake := litellmtest.New("master-secret")
	t.Cleanup(fake.Close)
	t.Setenv("CONFORMANCE_LITELLM_KEY", "master-secret")
	cfgs := map[string]plugin.Config{
		"passthrough": {},
		"litellm":     {"url": fake.URL, "masterKeyEnv": "CONFORMANCE_LITELLM_KEY"},
	}
	fake.Providers = map[string][]string{ConformanceModel: {"bedrock", "anthropic"}}
	providers := map[string][]string{"litellm": {"anthropic", "bedrock"}}
	spenders := map[string]Spender{
		"litellm": func(k gateway.Key, usd float64) { require.True(t, fake.AddSpend(k.Value, usd)) },
	}
	for _, name := range gateway.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			cfg, ok := cfgs[name]
			require.True(t, ok, "add a conformance config for builtin gateway %q", name)
			g, err := gateway.Builtins.New(t.Context(), name, cfg, plugin.Host{})
			require.NoError(t, err)
			Run(t, g, spenders[name], providers[name])
			t.Run("over grpc", func(t *testing.T) {
				remote := grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (gateway.Gateway, error) {
					return gateway.Builtins.New(ctx, name, c, host)
				}, cfg)
				require.Equal(t, g.Info(), remote.Info(), "Info crosses the process boundary whole")
				Run(t, remote, spenders[name], providers[name])
			})
		})
	}
}
