package harness

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// needsAgent lists builtins that call a real agent (tag realagent).
var needsAgent = map[string]bool{"claude-code": true}

func TestBuiltinHarnesses(t *testing.T) {
	sp, err := sandbox.Builtins.New("process", nil)
	require.NoError(t, err)
	for _, name := range harness.Builtins.Names() {
		if needsAgent[name] {
			continue
		}
		t.Run(name, func(t *testing.T) {
			h, err := harness.Builtins.New(name, nil)
			require.NoError(t, err)
			sb, err := sp.Create(t.Context(), sandbox.Spec{
				Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
			Run(t, h, sb)
		})
	}
}
