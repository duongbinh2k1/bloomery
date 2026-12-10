//go:build docker

package sandboxdocker

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func run(t *testing.T, sb sandbox.Sandbox, script string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	res, err := sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"sh", "-c", script}, Stdout: &out, Stderr: &out})
	require.NoError(t, err)
	return out.String(), res.ExitCode
}

// TestContainerIsLockedDown checks the isolation the provider promises
// (DESIGN §13.2) from inside a real container.
func TestContainerIsLockedDown(t *testing.T) {
	sb, err := New(Config{}).Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}}, Timeout: time.Minute,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })

	out, _ := run(t, sb, "id -u")
	require.NotEqual(t, "0\n", out, "not root")
	_, code := run(t, sb, "touch /usr/bin/x")
	require.NotEqual(t, 0, code, "root filesystem is read-only")
	out, _ = run(t, sb, "grep CapEff /proc/self/status")
	require.Contains(t, out, "0000000000000000", "no effective capabilities")
	out, _ = run(t, sb, "grep NoNewPrivs /proc/self/status")
	require.Contains(t, out, "1")
	_, code = run(t, sb, "echo ok > /workspace/w && echo ok > /tmp/t && echo ok > $HOME/h")
	require.Equal(t, 0, code, "workspace, /tmp and HOME are writable")
	out, code = run(t, sb, "wget -q -T 3 -O- http://example.com 2>&1 || nc -w 3 1.1.1.1 80 </dev/null 2>&1")
	require.NotEqual(t, 0, code, "no network without an egress allowlist: %s", out)
	out, _ = run(t, sb, "awk 'NR>1 && $2==\"00000000\"' /proc/net/route")
	require.Empty(t, out, "the sandbox's private network has no default route")
}

func TestSandboxTimeoutDestroysContainer(t *testing.T) {
	sb, err := New(Config{}).Create(t.Context(), sandbox.Spec{Workdir: "/", Timeout: 2 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	time.Sleep(3 * time.Second)
	_, err = sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"true"}})
	require.Error(t, err)
}
