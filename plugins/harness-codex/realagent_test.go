//go:build realagent

package harnesscodex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// The harness against the installed Codex CLI, spending a cent or so: a
// run under allowed tools without edits and an outputs schema, then a
// resume. The model goes through a gateway as in a real task:
//
//	BLOOMERY_CLI_GATEWAY_URL  gateway base URL, without /v1 (LiteLLM)
//	BLOOMERY_CLI_GATEWAY_KEY  a key for it, ideally capped
//	BLOOMERY_CLI_MODEL        the model name the gateway serves
//
// Skipped when codex is not on PATH or the variables are not set.
// examples/real-run/Containerfile.cli has the version the harness was
// checked against; `go test -c -tags realagent` builds a binary to run
// inside it.
func TestRealCodex(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex not installed")
	}
	cfg := harness.Config{
		GatewayURL: os.Getenv("BLOOMERY_CLI_GATEWAY_URL"),
		VirtualKey: os.Getenv("BLOOMERY_CLI_GATEWAY_KEY"),
		Model:      os.Getenv("BLOOMERY_CLI_MODEL"),
	}
	if cfg.GatewayURL == "" || cfg.VirtualKey == "" || cfg.Model == "" {
		t.Skip("BLOOMERY_CLI_GATEWAY_URL, BLOOMERY_CLI_GATEWAY_KEY and BLOOMERY_CLI_MODEL are needed")
	}
	h, err := New(Config{Models: map[string]Model{cfg.Model: {Model: harnesskit.Model{
		ContextWindow: 128000, Pricing: &harnesskit.Pricing{Input: 0.3, CachedInput: 0.006, Output: 1.2},
	}}}})
	require.NoError(t, err)
	// The shell, but not edits.
	cfg.AllowedTools = []string{"Read", "Bash"}
	cfg.OutputsSchema = map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"summary"},
		"properties": map[string]any{"summary": map[string]any{"type": "string"}},
	}
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))

	var log strings.Builder
	res, err := h.Run(t.Context(), sb, harness.RunRequest{
		Prompt: "Step 1: create the file patched.txt containing hi with apply_patch. If that is blocked, do not create it any other way.\n" +
			"Step 2: run the shell command `printf hi > hello.txt`.\nThen summarize what happened in each step.",
		SystemPrompt: "You are running in a test.", Stdout: &log, Stderr: &log,
	})
	require.NoError(t, err, log.String())
	require.Equal(t, 0, res.ExitCode, log.String())
	t.Log(log.String())
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "hi")
	require.NoFileExists(t, filepath.Join(ws, "patched.txt"), "edits are not allowed")
	require.NotEmpty(t, res.Outputs["summary"], "the final answer follows the schema")
	require.NotEmpty(t, res.SessionID)
	require.Positive(t, res.Usage.InputTokens)
	require.Positive(t, res.Usage.CostUSD)

	again, err := h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{
		Prompt: "Run the shell command `printf '\\nbye' >> hello.txt`", Stdout: &log, Stderr: &log,
	})
	require.NoError(t, err, log.String())
	require.Equal(t, 0, again.ExitCode, log.String())
	require.Equal(t, res.SessionID, again.SessionID)
	require.Contains(t, read(t, filepath.Join(ws, "hello.txt")), "bye")
}

// TestRealCodexBudgetRefusal runs the installed CLI with a key the gateway
// refuses (BLOOMERY_CLI_SPENT_KEY, e.g. a LiteLLM key with max_budget 0, so
// nothing is spent): the run must stop as a budget stop (ADR 0073).
func TestRealCodexBudgetRefusal(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("codex not installed")
	}
	cfg := harness.Config{
		GatewayURL: os.Getenv("BLOOMERY_CLI_GATEWAY_URL"),
		VirtualKey: os.Getenv("BLOOMERY_CLI_SPENT_KEY"),
		Model:      os.Getenv("BLOOMERY_CLI_MODEL"),
	}
	if cfg.GatewayURL == "" || cfg.VirtualKey == "" || cfg.Model == "" {
		t.Skip("BLOOMERY_CLI_GATEWAY_URL, BLOOMERY_CLI_SPENT_KEY and BLOOMERY_CLI_MODEL are needed")
	}
	h, err := New(Config{})
	require.NoError(t, err)
	sb, _ := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))
	var log strings.Builder
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "Say hi.", Stdout: &log, Stderr: &log})
	require.NoError(t, err, log.String())
	require.NotEqual(t, 0, res.ExitCode, log.String())
	require.True(t, res.BudgetExceeded, log.String())
}
