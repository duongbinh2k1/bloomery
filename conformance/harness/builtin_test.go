package harness

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// configs gives builtins that call a real agent a fake one with the same
// interface; the real CLI is tested behind the realagent tag.
func configs(t *testing.T) map[string]plugin.Config {
	fake, err := filepath.Abs("../../plugins/harness-claudecode/testdata/fake-claude")
	require.NoError(t, err)
	return map[string]plugin.Config{"claude-code": {"command": []any{fake}}}
}

func TestBuiltinHarnesses(t *testing.T) {
	sp, err := sandbox.Builtins.New("process", nil)
	require.NoError(t, err)
	cfgs := configs(t)
	for _, name := range harness.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			h, err := harness.Builtins.New(name, cfgs[name])
			require.NoError(t, err)
			sb, err := sp.Create(t.Context(), sandbox.Spec{
				Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
			Run(t, h, sb)
			t.Run("over grpc", func(t *testing.T) {
				h := grpcadapter.Connect(t, func(c plugin.Config) (harness.Harness, error) { return harness.Builtins.New(name, c) }, cfgs[name])
				sb, err := sp.Create(t.Context(), sandbox.Spec{
					Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
				Run(t, h, sb)
			})
		})
	}
}
