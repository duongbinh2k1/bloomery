package sandbox

import (
	"flag"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

var pluginPath = flag.String("plugin", "", "run the suite against this out-of-process plugin binary (default: build examples/plugins/sandbox-echo)")

// TestExternalPlugin runs the suite against a plugin in its own process,
// started through grpcadapter.Launch exactly as runners start them.
func TestExternalPlugin(t *testing.T) {
	bin := *pluginPath
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "sandbox-echo")
		out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
		require.NoError(t, err, string(out))
	}
	p, closer, err := grpcadapter.Launch[sandbox.Provider](t.Context(), bin, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closer.Close() })
	Run(t, p)
}
