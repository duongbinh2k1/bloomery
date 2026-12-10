//go:build realagent

package harnessclaudecode

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// TestRealCLI runs the installed `claude` CLI (needs its own login or
// ANTHROPIC_API_KEY, and spends a few cents): one run, then a resume.
func TestRealCLI(t *testing.T) {
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude CLI not installed")
	}
	sb, ws := box(t)
	h := New(Config{Command: []string{bin}})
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
