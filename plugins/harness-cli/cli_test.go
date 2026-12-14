package harnesscli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

func fakeAgent(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("testdata/fake-agent")
	require.NoError(t, err)
	return p
}

func box(t *testing.T) (sandbox.Sandbox, string) {
	t.Helper()
	ws := t.TempDir()
	sb, err := sandboxprocess.New(sandboxprocess.Config{}).Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: ws, Target: "/workspace"}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb, ws
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

// codexLike is a profile shaped like the Codex example.
func codexLike(t *testing.T) Profile {
	return Profile{
		Version: "test-1",
		Command: []string{fakeAgent(t)},
		Args: [][]string{
			{"--json"}, {"--model", "${model}"}, {"--tools", "${allowedTools}"}, {"--max-turns", "${maxTurns}"},
		},
		ResumeArgs: [][]string{{"--tools", "${allowedTools}"}, {"resume", "${session}"}},
		Env: map[string]string{
			"AGENT_HOME": "${stateDir}/agent", "AGENT_KEY": "${gatewayKey}", "AGENT_BASE": "${gatewayURL}",
		},
		SkillsDir: "agent/skills",
		MCP:       &MCPConfig{File: "agent/config.toml", Format: codexTOML},
		Files:     map[string]string{"agent/settings.json": `{"auth":"gateway"}`},
		Output: Output{
			Format: formatJSONL, SessionID: []string{"thread_id"},
			InputTokens: []string{"usage.input_tokens"}, OutputTokens: []string{"usage.output_tokens"},
			Failure: []string{"type=turn.failed"},
		},
	}
}

func TestRegisteredAndValidatedFromConfig(t *testing.T) {
	_, err := harness.Builtins.New(t.Context(), Name, plugin.Config{"command": []any{"agent"}, "output": map[string]any{"format": "xml"}}, plugin.Host{})
	require.ErrorContains(t, err, `output.format "xml"`)
	_, err = harness.Builtins.New(t.Context(), Name, plugin.Config{"command": []any{"agent"}, "output": map[string]any{"format": "text"}, "extra": 1}, plugin.Host{})
	require.ErrorContains(t, err, "extra")
	h, err := harness.Builtins.New(t.Context(), Name, plugin.Config{"command": []any{"agent"}, "output": map[string]any{"format": "text"}}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, harness.Info{Name: Name, Version: "0"}, h.Info())
}

func TestRunAndResume(t *testing.T) {
	ctx := t.Context()
	sb, ws := box(t)
	h, err := New(codexLike(t))
	require.NoError(t, err)
	require.Equal(t, harness.Info{Name: Name, Version: "test-1", SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())

	_, err = h.Run(ctx, sb, harness.RunRequest{Prompt: "x"})
	require.ErrorContains(t, err, "Prepare was not called")

	require.NoError(t, h.Prepare(ctx, sb, harness.Config{
		Model: "o5", AllowedTools: []string{"shell", "edit"},
		GatewayURL: "http://gateway.invalid", VirtualKey: "sk-virtual",
		Skills:     []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}},
		MCPServers: []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid/docs"}},
	}))
	state := filepath.Join(ws, harness.StateDir)
	require.Equal(t, "# PDF", read(t, filepath.Join(state, "agent/skills/pdf/SKILL.md")))
	require.Equal(t, `{"auth":"gateway"}`, read(t, filepath.Join(state, "agent/settings.json")))
	require.Equal(t, "[mcp_servers.\"docs\"]\nurl = \"http://mcp.invalid/docs\"\n\n", read(t, filepath.Join(state, "agent/config.toml")))

	var stdout bytes.Buffer
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "write notes", SystemPrompt: "be brief", Stdout: &stdout})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 0, SessionID: "thr-0001", Usage: harness.Usage{InputTokens: 150, OutputTokens: 15}}, res)
	require.Contains(t, stdout.String(), "fake-agent: exit 0, 150 input / 15 output tokens, $0.0000, session thr-0001")
	require.Equal(t, "be brief\n\nwrite notes\n", read(t, filepath.Join(ws, "notes.md")))

	res, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "fix the tests"})
	require.NoError(t, err)
	require.Equal(t, "thr-0001", res.SessionID)

	calls := read(t, filepath.Join(state, "agent/calls.log"))
	// The key reaches the environment, never the arguments; maxTurns was
	// not set so its group is left out; the helper variable is unset.
	require.Contains(t, calls, "args=--json --model o5 --tools shell,edit\nkey=set base=http://gateway.invalid abs=unset\nstdin=be brief\n\nwrite notes\n")
	require.Contains(t, calls, "args=--tools shell,edit resume thr-0001\n")
	require.NotContains(t, calls, "sk-virtual")
}

func TestRefusesWhatTheProfileCannotPass(t *testing.T) {
	sb, _ := box(t)
	h, err := New(Profile{Command: []string{fakeAgent(t)}, Output: Output{Format: formatText}})
	require.NoError(t, err)
	err = h.Prepare(t.Context(), sb, harness.Config{
		AllowedTools: []string{"Read"},
		Skills:       []harness.Skill{{Name: "pdf"}},
		MCPServers:   []harness.MCPServer{{Name: "docs", URL: "http://x"}},
	})
	require.ErrorContains(t, err, "cannot pass allowed tools (no ${allowedTools} in args), skills (no skillsDir), MCP servers (no mcp)")
	_, err = h.Resume(t.Context(), sb, "s", harness.RunRequest{})
	require.ErrorIs(t, err, harness.ErrResumeNotSupported)
	// Without restrictions it runs; maxTurns is reported, not enforced.
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{MaxTurns: 5}))
}

func TestFailures(t *testing.T) {
	ctx := t.Context()
	run := func(t *testing.T, mode string) (harness.RunResult, error) {
		sb, _ := box(t)
		h, err := New(codexLike(t))
		require.NoError(t, err)
		require.NoError(t, h.Prepare(ctx, sb, harness.Config{}))
		return h.Run(ctx, sb, harness.RunRequest{Prompt: "p", Env: map[string]string{"FAKE_AGENT": mode}})
	}
	res, err := run(t, "failed")
	require.NoError(t, err)
	require.Equal(t, 1, res.ExitCode, "a failure event fails a run that exited 0")
	require.Equal(t, "thr-0001", res.SessionID)

	res, err = run(t, "crash")
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 2}, res)
	require.False(t, res.BudgetExceeded, "a crash is not a budget stop")

	// ADR 0073: the gateway's refusal of a spent key, in a failure event or
	// on stderr, is a budget stop.
	res, err = run(t, "budget")
	require.NoError(t, err)
	require.True(t, res.BudgetExceeded)
	require.Equal(t, 1, res.ExitCode)
	res, err = run(t, "budget-stderr")
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 1, BudgetExceeded: true}, res)
	res, err = run(t, "budget-retried")
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.False(t, res.BudgetExceeded, "only a failed run is a budget stop")

	_, err = run(t, "silent")
	require.ErrorContains(t, err, "printed no JSON events")
}

func TestPromptInArgumentsAndTextOutput(t *testing.T) {
	sb, ws := box(t)
	h, err := New(Profile{
		Command: []string{"sh", "-c", `printf '%s|' "$@" >args.txt; cat >stdin.txt; echo "plain text"`, "agent"},
		Args:    [][]string{{"--message", "${prompt}"}, {"--config", "${mcpConfig}"}},
		Output:  Output{Format: formatText},
	})
	require.NoError(t, err)
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "fix it", SystemPrompt: "rules"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{}, res)
	// No group carries the system prompt, so it goes before the prompt.
	require.Equal(t, "--message|rules\n\nfix it|", read(t, filepath.Join(ws, "args.txt")))
	require.Empty(t, read(t, filepath.Join(ws, "stdin.txt")))

	h, err = New(Profile{
		Command: []string{"sh", "-c", `printf '%s|' "$@" >args.txt; cat >stdin.txt`, "agent"},
		Args:    [][]string{{"--system", "${systemPrompt}"}},
		Output:  Output{Format: formatText},
	})
	require.NoError(t, err)
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	_, err = h.Run(t.Context(), sb, harness.RunRequest{Prompt: "fix it", SystemPrompt: "rules"})
	require.NoError(t, err)
	require.Equal(t, "--system|rules|", read(t, filepath.Join(ws, "args.txt")))
	require.Equal(t, "fix it", read(t, filepath.Join(ws, "stdin.txt")))
}
