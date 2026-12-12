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
	h := realCLI(t)
	sb, ws := box(t)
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

// TestRealCLIReadsAgentsMD checks that the installed CLI follows the
// repository's AGENTS.md when there is no CLAUDE.md, whether it reads the
// file itself or the harness imports it (ADR 0055).
func TestRealCLIReadsAgentsMD(t *testing.T) {
	h := realCLI(t)
	sb, ws := box(t)
	write(t, filepath.Join(ws, "AGENTS.md"), "# Project rules\n\nThe project codeword is HERON-7731.\n")
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{MaxTurns: 3, AllowedTools: []string{"Write"}}))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "Create word.txt containing only the project codeword from your project instructions."})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.Contains(t, read(t, filepath.Join(ws, "word.txt")), "HERON-7731")
}

// realCLI returns the harness around the installed `claude` CLI, skipping
// the test without one or without ANTHROPIC_API_KEY.
func realCLI(t *testing.T) *Harness {
	t.Helper()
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
	return New(Config{Command: []string{bin}, Env: env})
}
