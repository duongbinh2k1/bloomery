package artifact

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// needsNetwork lists builtins the default run leaves out (s3 needs a server).
var needsNetwork = map[string]bool{"s3": true}

func TestBuiltinStores(t *testing.T) {
	cfgs := map[string]plugin.Config{"fs": {"dir": t.TempDir()}}
	for _, name := range artifact.Builtins.Names() {
		if needsNetwork[name] {
			continue
		}
		t.Run(name, func(t *testing.T) {
			cfg, ok := cfgs[name]
			require.True(t, ok, "add a conformance config for builtin store %q", name)
			s, err := artifact.Builtins.New(name, cfg)
			require.NoError(t, err)
			Run(t, s)
		})
	}
}
