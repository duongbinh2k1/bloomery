package signer

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// configs gives each builtin a working configuration.
func configs(t *testing.T) map[string]plugin.Config {
	return map[string]plugin.Config{
		"file": {"path": filepath.Join(t.TempDir(), "k.pem"), "create": true},
	}
}

func TestBuiltinSigners(t *testing.T) {
	cfgs := configs(t)
	for _, name := range signer.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			cfg, ok := cfgs[name]
			require.True(t, ok, "add a conformance config for builtin signer %q", name)
			s, err := signer.Builtins.New(t.Context(), name, cfg, plugin.Host{})
			require.NoError(t, err)
			Run(t, s)
			t.Run("over grpc", func(t *testing.T) {
				Run(t, grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (signer.Signer, error) {
					return signer.Builtins.New(ctx, name, c, host)
				}, cfg))
			})
		})
	}
}
