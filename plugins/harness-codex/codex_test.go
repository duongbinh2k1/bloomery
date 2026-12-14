package harnesscodex

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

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

// replaying is the harness with its CLI replaced by a script that prints
// output recorded from codex-cli 0.177.4 (testdata/output) and logs its
// arguments, environment and stdin (harness-cli's replay-agent).
func replaying(t *testing.T, recording string, cfg Config) *Harness {
	t.Helper()
	bin, err := filepath.Abs("../harness-cli/testdata/replay-agent")
	require.NoError(t, err)
	out, err := filepath.Abs("testdata/output/" + recording)
	require.NoError(t, err)
	cfg.Command = []string{bin, out}
	h, err := New(cfg)
	require.NoError(t, err)
	return h
}

var prices = &harnesskit.Pricing{Input: 0.3, CachedInput: 0.006, Output: 1.2}

func TestRegistered(t *testing.T) {
	h, err := harness.Builtins.New(t.Context(), Name, plugin.Config{"models": map[string]any{"m": map[string]any{"contextWindow": 1000}}}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, harness.Info{Name: Name, Version: Version, SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())
	for cfg, want := range map[string]string{
		`{"models":{"m":{"reasoningEffort":"huge"}}}`:   "reasoningEffort",
		`{"models":{"m":{"contextWindow":-1}}}`:         "must not be negative",
		`{"env":{"BLOOMERY_GATEWAY_KEY":"x"}}`:          "set by the harness",
		`{"models":{"m":{"pricing":{"input":-1}}}}`:     "must not be negative",
		`{"command":["codex"],"unknownField":true}`:     "unknownField",
		`{"models":{"m":{"contextWindow":"lots"}}}`:     "contextWindow",
		`{"env":{"CODEX_HOME":"/somewhere/else/home"}}`: "set by the harness",
	} {
		var c plugin.Config
		require.NoError(t, json.Unmarshal([]byte(cfg), &c))
		_, err := harness.Builtins.New(t.Context(), Name, c, plugin.Host{})
		require.ErrorContains(t, err, want, cfg)
	}
}

func TestRunWithSchemaToolsAndGateway(t *testing.T) {
	ctx := t.Context()
	h := replaying(t, "schema.jsonl", Config{Models: map[string]Model{
		"deepseek-flash-openai": {Model: harnesskit.Model{ContextWindow: 128000, Pricing: prices}, ReasoningEffort: "low"},
	}})
	sb, ws := box(t)
	_, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "x"})
	require.ErrorContains(t, err, "Prepare was not called")

	schema := map[string]any{"type": "object", "required": []any{"summary"}}
	require.NoError(t, h.Prepare(ctx, sb, harness.Config{
		Model: "deepseek-flash-openai", MaxTurns: 7, GatewayURL: "http://gateway.invalid/", VirtualKey: "sk-virtual",
		AllowedTools:  []string{"Read", "Edit", "mcp__jira__search"},
		OutputsSchema: schema,
		Skills:        []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}},
		MCPServers:    []harness.MCPServer{{Name: "jira", URL: "http://jira.invalid/mcp"}, {Name: "fs", Command: []string{"mcp-fs"}}},
	}))
	state := filepath.Join(ws, harness.StateDir)
	require.Equal(t, "# PDF", read(t, filepath.Join(state, "codex/skills/pdf/SKILL.md")))

	var stdout bytes.Buffer
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "summarize", SystemPrompt: `be "brief"`, Stdout: &stdout})
	require.NoError(t, err)
	// The recorded turn: 16478 input of which 15744 cached, 182 output.
	require.Equal(t, harness.RunResult{
		SessionID: "01a26e84-5841-7521-9bc6-c20265c502b8",
		Usage:     harness.Usage{InputTokens: 16478, OutputTokens: 182, CostUSD: prices.Cost(16478, 15744, 182)},
		Outputs:   map[string]any{"summary": "`calc.py` defines a single `add(a, b)` function returning the sum of `a` and `b`.", "openQuestions": []any{}},
	}, res)
	require.Contains(t, stdout.String(), "codex: Bash is not allowed")
	require.Contains(t, stdout.String(), "maxTurns 7 is not enforced")
	require.Contains(t, stdout.String(), "codex: exit 0, 16478 input / 182 output tokens, $0.0005, session 01a26e84-5841-7521-9bc6-c20265c502b8")

	require.Equal(t, `# Written by Bloomery's codex harness before every run; edits are lost.
model_provider = "bloomery"
model_context_window = 128000
model_auto_compact_token_limit = 115200
model_reasoning_effort = "low"
developer_instructions = "be \"brief\""
web_search = "disabled"

[analytics]
enabled = false

[features]
apps = false
plugins = false
remote_plugin = false

[model_providers.bloomery]
name = "Bloomery gateway"
base_url = "http://gateway.invalid/v1"
env_key = "BLOOMERY_GATEWAY_KEY"
wire_api = "responses"
supports_websockets = false

[mcp_servers."jira"]
url = "http://jira.invalid/mcp"
enabled_tools = ["search"]

[mcp_servers."fs"]
command = "mcp-fs"
args = []
enabled_tools = []

`, read(t, filepath.Join(state, "codex/config.toml")))
	require.JSONEq(t, `{"type":"object","required":["summary"]}`, read(t, filepath.Join(state, "codex-outputs.schema.json")))
	require.Contains(t, read(t, filepath.Join(state, "codex/hooks.json")), `apply_patch|mcp__jira__search|view_image) exit 0`)

	_, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)
	log := read(t, filepath.Join(state, "replay.log"))
	opts := "exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox --dangerously-bypass-hook-trust --model deepseek-flash-openai --output-schema .bloomery/harness/codex-outputs.schema.json"
	require.Contains(t, log, "args="+opts+"\n")
	require.Contains(t, log, "args="+opts+" resume 01a26e84-5841-7521-9bc6-c20265c502b8\n")
	require.Contains(t, log, "env BLOOMERY_GATEWAY_KEY=<key>\n")
	require.Regexp(t, `env CODEX_HOME=/\S+/\.bloomery/harness/codex\n`, log, "absolute")
	require.Contains(t, log, "stdin=summarize\n")
	require.NotContains(t, log, "sk-virtual")
	for _, f := range []string{"codex/config.toml", "codex/hooks.json", "codex-outputs.schema.json"} {
		require.NotContains(t, read(t, filepath.Join(state, f)), "sk-virtual", f)
	}
}

func TestUnrestrictedRun(t *testing.T) {
	ctx := t.Context()
	h := replaying(t, "hook-denied.jsonl", Config{IgnoreOutputsSchema: true})
	sb, ws := box(t)
	require.NoError(t, h.Prepare(ctx, sb, harness.Config{Model: "o5", VirtualKey: "sk-virtual", OutputsSchema: map[string]any{"type": "object"}}))
	var stdout bytes.Buffer
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "go", Stdout: &stdout})
	require.NoError(t, err)
	// No prices: no cost. The schema is ignored, so no outputs.
	require.Equal(t, harness.RunResult{SessionID: "01a26e87-eee0-72f1-9039-fd6ed9eea72c", Usage: harness.Usage{InputTokens: 34609, OutputTokens: 2270}}, res)
	require.Contains(t, stdout.String(), "ignoreOutputsSchema is set")
	state := filepath.Join(ws, harness.StateDir)
	conf := read(t, filepath.Join(state, "codex/config.toml"))
	require.NotContains(t, conf, "model_provider")
	require.NotContains(t, conf, "web_search")
	require.NotContains(t, conf, "developer_instructions")
	require.Equal(t, "{}\n", read(t, filepath.Join(state, "codex/hooks.json")))
	require.NoFileExists(t, filepath.Join(state, "codex-outputs.schema.json"))
	log := read(t, filepath.Join(state, "replay.log"))
	require.Contains(t, log, "args=exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox --model o5\n")
	require.Contains(t, log, "env CODEX_API_KEY=<key>\n", "no gateway: Codex's own provider")
}

func TestFailures(t *testing.T) {
	ctx := t.Context()
	run := func(t *testing.T, output string) (harness.RunResult, error) {
		sb, ws := box(t)
		require.NoError(t, os.WriteFile(filepath.Join(ws, "out.jsonl"), []byte(output), 0o644))
		h, err := New(Config{Command: []string{"sh", "-c", `cat out.jsonl; read -r code <code 2>/dev/null; exit "${code:-0}"`}})
		require.NoError(t, err)
		require.NoError(t, h.Prepare(ctx, sb, harness.Config{OutputsSchema: map[string]any{"type": "object"}}))
		return h.Run(ctx, sb, harness.RunRequest{Prompt: "p"})
	}
	res, err := run(t, `{"type":"thread.started","thread_id":"t-1"}`+"\n"+`{"type":"error","message":"Reconnecting... 2/5"}`+"\n"+
		`{"type":"turn.failed","error":{"message":"rate limited"}}`+"\n")
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 1, SessionID: "t-1"}, res, "turn.failed fails a run that exited 0, without outputs")

	res, err = run(t, `{"type":"thread.started","thread_id":"t-2"}`+"\n"+`{"type":"error","message":"Reconnecting... 2/5"}`+"\n"+
		`{"type":"item.completed","item":{"type":"agent_message","text":"not json"}}`+"\n"+`{"type":"turn.completed","usage":{"input_tokens":5}}`)
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{SessionID: "t-2", Usage: harness.Usage{InputTokens: 5}}, res, "a reconnect does not fail it; a non-JSON answer gives no outputs")

	_, err = run(t, "")
	require.ErrorContains(t, err, "printed no JSON events")
}

func TestCrashBeforeEvents(t *testing.T) {
	sb, _ := box(t)
	h, err := New(Config{Command: []string{"sh", "-c", "echo boom >&2; exit 2"}})
	require.NoError(t, err)
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	res, err := h.Resume(t.Context(), sb, "t-9", harness.RunRequest{Prompt: "p"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 2, SessionID: "t-9"}, res)
	_, err = h.Resume(t.Context(), sb, "", harness.RunRequest{})
	require.ErrorContains(t, err, "needs a session id")
}

func TestMapTools(t *testing.T) {
	cases := []struct {
		in      []string
		allow   []string
		mcp     map[string][]string
		web     bool
		bashOK  bool
		wantErr string
	}{
		{in: nil, web: true, bashOK: true},
		{in: []string{"Read", "Write", "Edit", "Glob", "Grep", "Bash"}, allow: []string{"Bash", "apply_patch", "view_image"}, mcp: map[string][]string{}, bashOK: true},
		{in: []string{"Glob"}, mcp: map[string][]string{}},
		{in: []string{"WebSearch", "TodoWrite"}, allow: []string{"update_plan", "web_search"}, mcp: map[string][]string{}, web: true},
		{in: []string{"mcp__jira__search", "mcp__jira__get", "mcp__docs", "mcp__docs__x"}, allow: []string{"mcp__docs__*", "mcp__docs__x", "mcp__jira__get", "mcp__jira__search"},
			mcp: map[string][]string{"jira": {"search", "get"}, "docs": nil}},
		{in: []string{"Bash(mvn *)"}, wantErr: "cannot be enforced"},
		{in: []string{"Edit(src/**)"}, wantErr: "cannot be enforced"},
		{in: []string{"Task"}, wantErr: "Codex has no such tool"},
		{in: []string{"Bash("}, wantErr: "want Name or Name(pattern)"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.in, ","), func(t *testing.T) {
			p, err := mapTools(tc.in)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, len(tc.in) > 0, p.restricted)
			require.Equal(t, tc.allow, p.allow)
			require.Equal(t, tc.mcp, p.mcpTools)
			require.Equal(t, tc.web, p.webSearch)
			require.Equal(t, !tc.bashOK, len(p.notes) > 0)
		})
	}
}

// The hook runs as Codex runs it, on the events Codex sent in a recorded
// run (testdata/hook-events.jsonl): allowed tools pass, others are blocked
// with exit 2, which Codex reports to the model.
func TestHookBlocksWhatIsNotAllowed(t *testing.T) {
	raw, err := os.ReadFile("testdata/hook-events.jsonl")
	require.NoError(t, err)
	events := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, events, 4)
	run := func(allow []string, event string) (int, string) {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", hookCommand(allow))
		cmd.Stdin = strings.NewReader(event)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if err != nil {
			require.ErrorAs(t, err, &ee)
			return ee.ExitCode(), stderr.String()
		}
		return 0, stderr.String()
	}
	// Events: Bash, Bash, Bash (apply_patch through the shell), apply_patch.
	code, _ := run([]string{"Bash"}, events[0])
	require.Equal(t, 0, code)
	code, msg := run([]string{"Bash"}, events[3])
	require.Equal(t, 2, code)
	require.Contains(t, msg, "does not allow the tool apply_patch")
	code, _ = run([]string{"apply_patch"}, events[3])
	require.Equal(t, 0, code)
	code, _ = run([]string{"apply_patch"}, events[2])
	require.Equal(t, 2, code, "a command that names apply_patch is still Bash")
	code, _ = run(nil, events[0])
	require.Equal(t, 2, code)
	code, _ = run([]string{"mcp__jira__*"}, `{"tool_name":"mcp__jira__search","tool_input":{}}`)
	require.Equal(t, 0, code)
	code, _ = run([]string{"mcp__jira__*"}, `{"tool_name":"mcp__jirax__search"}`)
	require.Equal(t, 2, code)
	// A tool name hidden in the input does not count; no name is blocked.
	code, _ = run([]string{"Bash"}, `{"tool_name":"apply_patch","tool_input":{"command":"echo \"tool_name\":\"Bash\""}}`)
	require.Equal(t, 2, code)
	code, _ = run([]string{"Bash"}, `{}`)
	require.Equal(t, 2, code)
	code, _ = run([]string{"Bash"}, "{\n  \"tool_name\": \"Bash\"\n}")
	require.Equal(t, 0, code, "pretty-printed events work too")
}

// ADR 0073: the gateway's refusal of a spent key, as Codex 0.177.4 prints
// it behind LiteLLM (it retries five times first), stops the run as a
// budget stop; another failure does not.
func TestBudgetRefusal(t *testing.T) {
	ctx := t.Context()
	run := func(t *testing.T, output, stderr string) harness.RunResult {
		sb, ws := box(t)
		require.NoError(t, os.WriteFile(filepath.Join(ws, "out.jsonl"), []byte(output), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(ws, "err.txt"), []byte(stderr), 0o644))
		h, err := New(Config{Command: []string{"sh", "-c", "cat out.jsonl; cat err.txt >&2; exit 1"}})
		require.NoError(t, err)
		require.NoError(t, h.Prepare(ctx, sb, harness.Config{}))
		res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "p"})
		require.NoError(t, err)
		return res
	}
	const refused = `unexpected status 422 Unprocessable Entity: Budget has been exceeded! Key=key (sk-...8Ufw) Current cost: 0.0, Max budget: 0.0, url: http://gw:4000/v1/responses`
	res := run(t, `{"type":"thread.started","thread_id":"t-1"}`+"\n"+`{"type":"turn.started"}`+"\n"+
		`{"type":"error","message":"Reconnecting... 1/5 (`+refused+`)"}`+"\n"+
		`{"type":"turn.failed","error":{"message":"`+refused+`"}}`+"\n", "")
	require.Equal(t, harness.RunResult{ExitCode: 1, SessionID: "t-1", BudgetExceeded: true}, res)

	res = run(t, `{"type":"thread.started","thread_id":"t-2"}`+"\n"+`{"type":"turn.failed","error":{"message":"rate limited"}}`+"\n", "")
	require.False(t, res.BudgetExceeded, "another failure is not a budget stop")

	res = run(t, "", "Error: "+refused+"\n")
	require.True(t, res.BudgetExceeded, "a refusal on stderr before any event counts too")
}
