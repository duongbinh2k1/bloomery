package pluginhost_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

func TestOpenBuiltinAndExternal(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "sandbox-echo")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))

	h, err := pluginhost.New(map[string]pluginhost.External{"echo": {Path: bin}, "process": {Path: bin}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, h.Close()) })

	p, err := pluginhost.Open(t.Context(), h, sandbox.Builtins, "process", nil)
	require.ErrorContains(t, err, "name of a builtin")
	require.Nil(t, p)

	p, err = pluginhost.Open(t.Context(), nil, sandbox.Builtins, "process", nil)
	require.NoError(t, err)
	require.Equal(t, "process", p.Info().Name)

	p, err = pluginhost.Open(t.Context(), h, sandbox.Builtins, "echo", nil)
	require.NoError(t, err)
	require.Equal(t, "echo", p.Info().Name, "served by the external binary")

	_, err = pluginhost.Open(t.Context(), h, sandbox.Builtins, "nope", nil)
	require.ErrorContains(t, err, "unknown sandbox plugin")

	_, err = pluginhost.New(map[string]pluginhost.External{"x": {}})
	require.ErrorContains(t, err, "needs a path or an oci ref")
}
