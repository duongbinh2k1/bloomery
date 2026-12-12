package sandbox

import (
	"context"
	"flag"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

var provider = flag.String("provider", "", "run the suite against this provider only (default: every builtin that runs without Docker)")

// needsDocker lists builtins the default run skips; run them with -provider.
var needsDocker = map[string]bool{"docker": true}

func TestBuiltinProviders(t *testing.T) {
	names := sandbox.Builtins.Names()
	if *provider != "" {
		names = []string{*provider}
	}
	require.NotEmpty(t, names)
	for _, name := range names {
		if *provider == "" && needsDocker[name] {
			continue
		}
		t.Run(name, func(t *testing.T) {
			p, err := sandbox.Builtins.New(t.Context(), name, nil, plugin.Host{})
			require.NoError(t, err)
			Run(t, p)
			t.Run("over grpc", func(t *testing.T) {
				Run(t, grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (sandbox.Provider, error) {
					return sandbox.Builtins.New(ctx, name, c, host)
				}, nil))
			})
		})
	}
}
