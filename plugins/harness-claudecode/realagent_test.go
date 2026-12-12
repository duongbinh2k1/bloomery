//go:build realagent

package harnessclaudecode

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// TestRealCLI runs the installed `claude` CLI and spends a few cents: one
// run, then a resume. The harness gives the CLI its own config directory
// and the sandbox a clean environment, so neither the CLI's login nor the
// caller's environment reaches it: the key goes in through the harness's
// env, as a runner's harnessConfig would pass it.
func TestRealCLI(t *testing.T) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude CLI not installed")
	}
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	env := map[string]string{"ANTHROPIC_API_KEY": key}
	if url := os.Getenv("ANTHROPIC_BASE_URL"); url != "" {
		env["ANTHROPIC_BASE_URL"] = url
	}
	sb, ws := box(t)
	h := New(Config{Command: []string{bin}, Env: env})
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{MaxTurns: 4, AllowedTools: []string{"Write", "Read"}}))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "Create hello.txt containing exactly: hi"})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.NotEmpty(t, res.SessionID)
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "hi")
	again, err := h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "Append a second line: bye"})
	require.NoError(t, err)
	require.Equal(t, 0, again.ExitCode)
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "bye")
}
