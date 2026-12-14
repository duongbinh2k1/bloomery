package harnessopencode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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
// output recorded from opencode 1.19.6 (testdata/output) and logs its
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

// configFrom finds OPENCODE_CONFIG_CONTENT in the replay log.
func configFrom(t *testing.T, log string) map[string]any {
	t.Helper()
	m := regexp.MustCompile(`(?m)^env OPENCODE_CONFIG_CONTENT=(.*)$`).FindAllStringSubmatch(log, -1)
	require.NotEmpty(t, m)
	var c map[string]any
	require.NoError(t, json.Unmarshal([]byte(m[len(m)-1][1]), &c))
	return c
}

func TestRegistered(t *testing.T) {
	h, err := harness.Builtins.New(t.Context(), Name, plugin.Config{"models": map[string]any{"m": map[string]any{"contextWindow": 1000}}}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, harness.Info{Name: Name, Version: Version, SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())
	for cfg, want := range map[string]string{
		`{"env":{"XDG_DATA_HOME":"/x"}}`:                      "set by the harness",
		`{"env":{"OPENCODE_CONFIG_CONTENT":"{}"}}`:            "set by the harness",
		`{"env":{"BLOOMERY_GATEWAY_KEY":"x"}}`:                "set by the harness",
		`{"models":{"m":{"maxOutputTokens":-5}}}`:             "must not be negative",
		`{"command":["opencode"],"permission":{"*":"allow"}}`: "permission",
	} {
		var c plugin.Config
		require.NoError(t, json.Unmarshal([]byte(cfg), &c))
		_, err := harness.Builtins.New(t.Context(), Name, c, plugin.Host{})
		require.ErrorContains(t, err, want, cfg)
	}
}

func TestRunWithPermissionsAndGateway(t *testing.T) {
	ctx := t.Context()
	h := replaying(t, "denied.jsonl", Config{Models: map[string]harnesskit.Model{
		"deepseek-flash-openai": {ContextWindow: 128000, MaxOutputTokens: 8192, Pricing: &harnesskit.Pricing{Input: 0.3, CachedInput: 0.006, Output: 1.2}},
	}})
	sb, ws := box(t)
	_, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "x"})
	require.ErrorContains(t, err, "Prepare was not called")
	require.NoError(t, h.Prepare(ctx, sb, harness.Config{
		Model: "deepseek-flash-openai", MaxTurns: 12, GatewayURL: "http://gateway.invalid", VirtualKey: "sk-virtual",
		AllowedTools:  []string{"Read", "Bash(python3 *)", "mcp__jira__search"},
		OutputsSchema: map[string]any{"type": "object", "required": []any{"summary"}},
		Skills:        []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}},
		MCPServers:    []harness.MCPServer{{Name: "jira", URL: "http://jira.invalid/mcp"}},
	}))
	state := filepath.Join(ws, harness.StateDir)
	require.Equal(t, "# PDF", read(t, filepath.Join(state, "opencode/config/opencode/skills/pdf/SKILL.md")))

	var stdout bytes.Buffer
	res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "do the steps", SystemPrompt: "Be brief.", Stdout: &stdout})
	require.NoError(t, err)
	// Five steps of the recorded run: input with cache reads, output with
	// reasoning, and the cost OpenCode priced.
	require.Equal(t, "ses_d9176373cffeBrshJRH5Odo7ct", res.SessionID)
	require.Equal(t, 0, res.ExitCode)
	require.Equal(t, int64(4011-56+4081-56+4246-69+4405-63+4680-179), res.Usage.InputTokens)
	require.Equal(t, int64(56+56+69+63+179), res.Usage.OutputTokens)
	require.InDelta(t, 0.000764484+0.00014574+0.000169308+0.000173976+0.000285612, res.Usage.CostUSD, 1e-12)
	require.Nil(t, res.Outputs, "outputs come from the file")
	require.Contains(t, stdout.String(), "opencode: 3 tool call(s) denied by the allowed tools\n")
	require.Contains(t, stdout.String(), "opencode: exit 0, 21000 input / 423 output tokens, $0.0015, session ses_d9176373cffeBrshJRH5Odo7ct\n")

	instr := read(t, filepath.Join(state, "opencode/instructions.md"))
	require.True(t, strings.HasPrefix(instr, "Be brief.\n\nWrite the task's outputs to .bloomery/outputs.json"), instr)
	require.Contains(t, instr, `"required": [`)

	_, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)
	log := read(t, filepath.Join(state, "replay.log"))
	require.Contains(t, log, "args=run --format json --model bloomery/deepseek-flash-openai\n")
	require.Contains(t, log, "args=run --format json --model bloomery/deepseek-flash-openai --session ses_d9176373cffeBrshJRH5Odo7ct\n")
	require.Contains(t, log, "env BLOOMERY_GATEWAY_KEY=<key>\n")
	require.Contains(t, log, "stdin=do the steps\n", "the system prompt is not glued to the prompt")
	require.Regexp(t, `env XDG_CONFIG_HOME=/\S+/\.bloomery/harness/opencode/config\n`, log, "absolute")
	require.Regexp(t, `env XDG_DATA_HOME=/\S+/\.bloomery/harness/opencode/data\n`, log)
	require.NotContains(t, log, "sk-virtual")

	raw := regexp.MustCompile(`(?m)^env OPENCODE_CONFIG_CONTENT=(.*)$`).FindStringSubmatch(log)[1]
	// Rules keep their order: deny everything first, then what is allowed.
	require.Contains(t, raw, `"permission":{"*":"deny","read":"allow","edit":"deny","glob":"deny","grep":"deny","list":"deny","bash":{"*":"deny","python3 *":"allow"},`)
	require.Contains(t, raw, `"jira_search":"allow"}`)
	c := configFrom(t, log)
	require.Equal(t, map[string]any{"bloomery": map[string]any{
		"npm": "@ai-sdk/openai-compatible", "name": "Bloomery gateway",
		"options": map[string]any{"baseURL": "http://gateway.invalid/v1", "apiKey": "{env:BLOOMERY_GATEWAY_KEY}"},
		"models": map[string]any{"deepseek-flash-openai": map[string]any{
			"limit": map[string]any{"context": 128000.0, "output": 8192.0},
			"cost":  map[string]any{"input": 0.3, "output": 1.2, "cache_read": 0.006},
		}},
	}}, c["provider"])
	require.Equal(t, map[string]any{"build": map[string]any{"steps": 12.0}}, c["agent"])
	require.Equal(t, []any{".bloomery/harness/opencode/instructions.md"}, c["instructions"])
	require.Equal(t, map[string]any{"jira": map[string]any{"type": "remote", "url": "http://jira.invalid/mcp", "enabled": true}}, c["mcp"])
}

func TestUnrestrictedRunWithoutGateway(t *testing.T) {
	h := replaying(t, "denied.jsonl", Config{})
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{Model: "anthropic/claude-x"}))
	_, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "go"})
	require.NoError(t, err)
	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	require.Contains(t, log, "args=run --format json --model anthropic/claude-x\n")
	c := configFrom(t, log)
	require.Equal(t, map[string]any{"autoupdate": false, "share": "disabled"}, c)
	require.NotContains(t, log, "BLOOMERY_GATEWAY_KEY")
}

func TestFailures(t *testing.T) {
	ctx := t.Context()
	run := func(t *testing.T, output string, exit string) (harness.RunResult, string, error) {
		sb, ws := box(t)
		require.NoError(t, os.WriteFile(filepath.Join(ws, "out.jsonl"), []byte(output), 0o644))
		h, err := New(Config{Command: []string{"sh", "-c", "cat out.jsonl; exit " + exit}})
		require.NoError(t, err)
		require.NoError(t, h.Prepare(ctx, sb, harness.Config{}))
		var stdout bytes.Buffer
		res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "p", Stdout: &stdout})
		return res, stdout.String(), err
	}
	res, log, err := run(t, `{"type":"step_start","sessionID":"ses_1"}`+"\n"+
		`{"type":"error","sessionID":"ses_1","error":{"name":"APIError","data":{"message":"model not found"}}}`, "0")
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 1, SessionID: "ses_1"}, res)
	require.Contains(t, log, "opencode: error: model not found\n")

	res, _, err = run(t, "", "3")
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{ExitCode: 3}, res)

	_, _, err = run(t, "not json\n", "0")
	require.ErrorContains(t, err, "printed no JSON events")
}

func TestUsageCountsReasoningAndCacheWrites(t *testing.T) {
	ev := newEvents()
	_, err := ev.lines.Write([]byte(`{"type":"step_finish","sessionID":"ses_1","part":{"tokens":{"input":10,"output":3,"reasoning":4,"cache":{"read":100,"write":20}},"cost":0.5}}` + "\n" +
		`{"type":"step_finish","sessionID":"ses_1","part":{"tokens":{"input":1,"output":1,"reasoning":0,"cache":{"read":0,"write":0}},"cost":0.25}}` + "\n"))
	require.NoError(t, err)
	ev.lines.Flush()
	require.Equal(t, harness.Usage{InputTokens: 131, OutputTokens: 8, CostUSD: 0.75}, ev.usage)
	require.Equal(t, "ses_1", ev.sessionID)
	require.False(t, ev.failed)
}

func TestPermission(t *testing.T) {
	deny := func(except ...string) map[string]string {
		m := map[string]string{}
		for _, k := range known {
			m[k] = "deny"
		}
		for _, k := range except {
			m[k] = "allow"
		}
		return m
	}
	cases := []struct {
		in      []string
		want    map[string]string
		bash    string
		extra   []string
		wantErr string
	}{
		{in: []string{"Read", "Edit", "Write", "Glob", "Grep", "Bash"}, want: deny("read", "edit", "glob", "grep", "bash")},
		{in: []string{"WebSearch", "TodoWrite", "Task", "Skill", "LS", "WebFetch"},
			want: deny("websearch", "codesearch", "todowrite", "todoread", "task", "skill", "list", "webfetch")},
		{in: []string{"Read", "Bash(go test *)", "Bash(git diff:*)"}, want: deny("read"), bash: `{"*":"deny","go test *":"allow","git diff *":"allow"}`},
		{in: []string{"Bash", "Bash(go test *)"}, want: deny("bash")},
		{in: []string{"mcp__jira", "mcp__docs__get"}, want: deny(), extra: []string{"jira_*", "docs_get"}},
		{in: []string{"Edit(src/**)"}, wantErr: "only Bash takes a pattern"},
		{in: []string{"Frobnicate"}, wantErr: "no such tool"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.in, ","), func(t *testing.T) {
			p, err := permission(tc.in)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, rule{"*", "deny"}, p[0])
			got := map[string]string{}
			var extra []string
			for _, r := range p[1:] {
				switch v := r.val.(type) {
				case string:
					if _, isKnown := tc.want[r.key]; isKnown {
						got[r.key] = v
					} else {
						extra = append(extra, r.key)
					}
				case ordered:
					raw, err := json.Marshal(v)
					require.NoError(t, err)
					require.Equal(t, tc.bash, string(raw))
					got[r.key] = "deny"
				}
			}
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.extra, extra)
		})
	}
	p, err := permission(nil)
	require.NoError(t, err)
	require.Nil(t, p)
}

// ADR 0073: OpenCode 1.19.6 prints the gateway's refusal of a spent key as
// an error event, which stops the run as a budget stop.
func TestBudgetRefusal(t *testing.T) {
	ctx := t.Context()
	run := func(t *testing.T, output string) harness.RunResult {
		sb, ws := box(t)
		require.NoError(t, os.WriteFile(filepath.Join(ws, "out.jsonl"), []byte(output), 0o644))
		h, err := New(Config{Command: []string{"sh", "-c", "cat out.jsonl; exit 1"}})
		require.NoError(t, err)
		require.NoError(t, h.Prepare(ctx, sb, harness.Config{}))
		res, err := h.Run(ctx, sb, harness.RunRequest{Prompt: "p"})
		require.NoError(t, err)
		return res
	}
	res := run(t, `{"type":"step_start","sessionID":"ses_1"}`+"\n"+
		`{"type":"error","sessionID":"ses_1","error":{"name":"APIError","data":{"message":"Budget has been exceeded! Key=key (sk-...8Ufw) Current cost: 0.0, Max budget: 0.0"}}}`)
	require.Equal(t, harness.RunResult{ExitCode: 1, SessionID: "ses_1", BudgetExceeded: true}, res)

	res = run(t, `{"type":"step_start","sessionID":"ses_2"}`+"\n"+
		`{"type":"error","sessionID":"ses_2","error":{"name":"APIError","data":{"message":"model not found"}}}`)
	require.False(t, res.BudgetExceeded)
}
