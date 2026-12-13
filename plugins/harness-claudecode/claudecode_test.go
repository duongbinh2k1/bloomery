package harnessclaudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

func fakeCLI(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("testdata/fake-claude")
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

func TestRunAndResume(t *testing.T) {
	ctx := t.Context()
	sb, ws := box(t)
	h := New(Config{Command: []string{fakeCLI(t)}})
	require.True(t, h.Info().SupportsResume)

	_, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "x"})
	require.ErrorContains(t, err, "Prepare was not called")

	require.NoError(t, h.Prepare(ctx, sb, harness.Config{
		Model: "sonnet", MaxTurns: 7, AllowedTools: []string{"Read", "Bash(git *)"},
		GatewayURL: "http://gateway.invalid", VirtualKey: "sk-virtual",
		Skills:     []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}},
		MCPServers: []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid"}, {Name: "fs", Command: []string{"mcp-fs", "--ro"}, Env: map[string]string{"A": "1"}}},
	}))
	require.Equal(t, "# PDF", read(t, filepath.Join(ws, configDir, "skills/pdf/SKILL.md")))
	var mcp map[string]map[string]map[string]any
	require.NoError(t, json.Unmarshal([]byte(read(t, filepath.Join(ws, mcpFile))), &mcp))
	require.Equal(t, "http", mcp["mcpServers"]["docs"]["type"])
	require.Equal(t, "mcp-fs", mcp["mcpServers"]["fs"]["command"])

	var stdout bytes.Buffer
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "write notes", Stdout: &stdout})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.Equal(t, "sess-0001", res.SessionID)
	require.Equal(t, harness.Usage{InputTokens: 150, OutputTokens: 40, CostUSD: 0.0125}, res.Usage)
	require.Contains(t, stdout.String(), "success, 3 turn(s)")
	require.Equal(t, "write notes\n", read(t, filepath.Join(ws, "notes/agent.md")))

	res, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "fix the tests"})
	require.NoError(t, err)
	require.Equal(t, "sess-0001", res.SessionID)

	calls := read(t, filepath.Join(ws, configDir, "fake-calls.log"))
	require.Contains(t, calls, "call resume= model=sonnet base_url=http://gateway.invalid key=set\nprompt=write notes\n")
	require.Contains(t, calls, "call resume=sess-0001 model=sonnet")
	require.Contains(t, calls, "prompt=fix the tests")
	require.NotContains(t, read(t, filepath.Join(ws, configDir, "fake-calls.log")), "sk-virtual")

	_, err = h.Resume(ctx, sb, "", harness.RunRequest{})
	require.ErrorContains(t, err, "needs a session id")
}

func TestArgs(t *testing.T) {
	h := New(Config{})
	got := h.args(prepared{cfg: harness.Config{Model: "opus", MaxTurns: 3, AllowedTools: []string{"Read", "Edit"}}, withMCP: true}, "s1", "be brief")
	require.Equal(t, []string{"-p", "--output-format", "json", "--permission-mode", "dontAsk", "--strict-mcp-config",
		"--resume", "s1", "--model", "opus", "--max-turns", "3", "--allowedTools", "Read,Edit",
		"--append-system-prompt", "be brief", "--mcp-config", mcpFile}, got)
	require.Equal(t, []string{"-p", "--output-format", "json", "--permission-mode", "dontAsk", "--strict-mcp-config"}, h.args(prepared{}, "", ""))
}

func TestFailures(t *testing.T) {
	cases := map[string]struct {
		mode   string
		exit   int
		budget bool
	}{
		"max turns is a failed run": {mode: "max_turns", exit: 1},
		"crash without a result":    {mode: "crash", exit: 2},
		"noise before the result":   {mode: "noise", exit: 0},
		// ADR 0073: the gateway's refusal of a spent key is reported as such.
		"the gateway refused a spent key": {mode: "budget", exit: 1, budget: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sb, _ := box(t)
			h := New(Config{Command: []string{fakeCLI(t)}, Env: map[string]string{"FAKE_CLAUDE": tc.mode}})
			require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
			res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "p"})
			require.NoError(t, err)
			require.Equal(t, tc.exit, res.ExitCode)
			require.Equal(t, tc.budget, res.BudgetExceeded)
		})
	}
}

func TestPrepareRejectsUnsafeNames(t *testing.T) {
	sb, _ := box(t)
	h := New(Config{})
	require.ErrorContains(t, h.Prepare(t.Context(), sb, harness.Config{Skills: []harness.Skill{{Name: "../x"}}}), "invalid skill name")
	require.ErrorContains(t, h.Prepare(t.Context(), sb, harness.Config{Skills: []harness.Skill{{Name: "ok",
		Files: []sandbox.File{{Path: "../../escape"}}}}}), "escapes the skill directory")
	require.ErrorContains(t, h.Prepare(t.Context(), sb, harness.Config{MCPServers: []harness.MCPServer{{Name: "x"}}}), "neither a command nor a URL")
}

func TestParse(t *testing.T) {
	_, err := parse(nil)
	require.ErrorContains(t, err, "printed no result")
	_, err = parse([]byte("not json"))
	require.ErrorContains(t, err, "unexpected output")
	_, err = parse([]byte(`{"type":"assistant"}`))
	require.ErrorContains(t, err, `unexpected output type "assistant"`)
	r, err := parse([]byte("log line\n" + `{"type":"result","session_id":"a"}`))
	require.NoError(t, err)
	require.Equal(t, "a", r.SessionID)
	require.True(t, strings.HasPrefix(orDash(""), "-"))
}
