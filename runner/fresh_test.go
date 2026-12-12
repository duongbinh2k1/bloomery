package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// ADR 0051: after an agent worked in the merge box, the merged commit is
// checked in a new sandbox over a work tree with only the commit's files,
// set up again. A file the agent left in the box is not there.
func TestIntegrateFreshSandbox(t *testing.T) {
	const check = "test -f a.txt && test -f b.txt && test -f .setup-ran && test ! -e leftover"
	for name, fresh := range map[string]bool{"fresh sandbox": true, "the agent's box": false} {
		t.Run(name, func(t *testing.T) {
			x, ws, up, repo := integrateExec(t, check)
			x.agentRan = true // as if an agent resolved a conflict in the box
			x.spec.Verify.FreshSandbox = fresh
			require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, "leftover"), []byte("x"), 0o600))
			out, err := x.integrate(t.Context(), ws)
			if !fresh {
				var te *taskError
				require.True(t, errors.As(err, &te), "the leftover is visible in the agent's box")
				require.Equal(t, CodeIntegrateVerify, te.code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, out.commit, gitT(t, repo, "rev-parse", "bloomery/run-1"))
			rep := uploadedReport(t, up)
			require.Equal(t, statusPassed, rep.Result)
			require.True(t, rep.FreshSandbox)
		})
	}
}

// Without an agent in the box, the box is already untouched: no second
// sandbox.
func TestIntegrateFreshSandboxWithoutAgent(t *testing.T) {
	x, ws, up, _ := integrateExec(t, "test -f a.txt")
	x.spec.Verify.FreshSandbox = true
	_, err := x.integrate(t.Context(), ws)
	require.NoError(t, err)
	require.False(t, uploadedReport(t, up).FreshSandbox)
}

// The fresh sandbox reaches neither the MCP gateway nor anything else the
// agent's had beyond the JobSpec's egress.
func TestFreshSandboxHasNoMCPGateway(t *testing.T) {
	x, _, _ := newExec(t, jobSpec{TaskID: "t1", Sandbox: &sandboxSection{EgressAllow: []string{"pypi.org:443"}}})
	x.mcpAddr = "127.0.0.1:7777"
	var got sandbox.Spec
	x.r.sandbox = recordingProvider{spec: &got}
	_, _ = x.sandbox(t.Context(), t.TempDir(), true)
	require.Contains(t, got.Egress.Allow, "127.0.0.1:7777")
	_, _ = x.sandbox(t.Context(), t.TempDir(), false)
	require.NotContains(t, got.Egress.Allow, "127.0.0.1:7777")
	require.Contains(t, got.Egress.Allow, "pypi.org:443")
}

// task.timeoutMinutes bounds every sandbox of a task together.
func TestSandboxTimeoutIsWhatIsLeft(t *testing.T) {
	x, _, _ := newExec(t, jobSpec{TaskID: "t1"})
	x.spec.Timeouts.TaskMinutes = 1
	var got sandbox.Spec
	x.r.sandbox = recordingProvider{spec: &got}
	_, _ = x.sandbox(t.Context(), t.TempDir(), true)
	require.InDelta(t, 60, got.Timeout.Seconds(), 1, "nothing spent yet")
	x.started = time.Now().Add(-2 * time.Minute)
	got = sandbox.Spec{}
	_, err := x.sandbox(t.Context(), t.TempDir(), false)
	require.ErrorContains(t, err, "minutes are spent")
	require.Empty(t, got.Mounts, "no sandbox is asked for")
}
