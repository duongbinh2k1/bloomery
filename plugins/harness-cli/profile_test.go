package harnesscli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

func TestProfileValidation(t *testing.T) {
	base := func() Profile {
		return Profile{Command: []string{"agent"}, Output: Output{Format: formatJSONL, SessionID: []string{"id"}}}
	}
	cases := []struct {
		name string
		edit func(*Profile)
		want string
	}{
		{"no command", func(p *Profile) { p.Command = nil }, "command is required"},
		{"variable in command", func(p *Profile) { p.Command = []string{"${model}"} }, "variables are not allowed in the command"},
		{"unknown variable", func(p *Profile) { p.Args = [][]string{{"--x", "${nope}"}} }, "unknown variable ${nope}"},
		{"key in args", func(p *Profile) { p.Args = [][]string{{"--key", "${gatewayKey}"}} }, "${gatewayKey} is only allowed in env"},
		{"empty group", func(p *Profile) { p.Args = [][]string{{}} }, "args[0]: empty group"},
		{"session in args", func(p *Profile) { p.Args = [][]string{{"--resume", "${session}"}} }, "${session} belongs in resumeArgs"},
		{"resume without session", func(p *Profile) { p.ResumeArgs = [][]string{{"resume", "--last"}} }, "resumeArgs must use ${session}"},
		{"resume drops tools", func(p *Profile) {
			p.Args = [][]string{{"--tools", "${allowedTools}"}}
			p.ResumeArgs = [][]string{{"resume", "${session}"}}
		}, "resumeArgs must use ${allowedTools} as args does"},
		{"resume without session path", func(p *Profile) {
			p.ResumeArgs = [][]string{{"resume", "${session}"}}
			p.Output.SessionID = nil
		}, "resumeArgs needs output.sessionID"},
		{"env name", func(p *Profile) { p.Env = map[string]string{"A-B": "x"} }, `env "A-B": invalid name`},
		{"reserved env", func(p *Profile) { p.Env = map[string]string{"BLOOMERY_ABS_ENV": "x"} }, "invalid name"},
		{"prompt in env", func(p *Profile) { p.Env = map[string]string{"P": "${prompt}"} }, "${prompt} is only allowed in args"},
		{"state dir mid-value", func(p *Profile) { p.Env = map[string]string{"HOME": "x/${stateDir}"} }, "${stateDir} must begin the value"},
		{"skills escape", func(p *Profile) { p.SkillsDir = "../skills" }, "skillsDir"},
		{"mcp absolute", func(p *Profile) { p.MCP = &MCPConfig{File: "/etc/mcp.json", Format: mcpServersJSON} }, "mcp.file"},
		{"mcp format", func(p *Profile) { p.MCP = &MCPConfig{File: "mcp.json", Format: "yaml"} }, `mcp.format "yaml"`},
		{"file escapes", func(p *Profile) { p.Files = map[string]string{"../settings.json": "{}"} }, "files:"},
		{"file is the mcp file", func(p *Profile) {
			p.MCP = &MCPConfig{File: "a/mcp.json", Format: mcpServersJSON}
			p.Files = map[string]string{"a/./mcp.json": "{}"}
		}, "is the mcp.file"},
		{"file in skills", func(p *Profile) {
			p.SkillsDir = "a/skills"
			p.Files = map[string]string{"a/skills/x/SKILL.md": "x"}
		}, "is inside skillsDir"},
		{"variable in file", func(p *Profile) { p.Files = map[string]string{"s.json": `{"key":"${gatewayKey}"}`} }, "variables are not allowed in file contents"},
		{"output format", func(p *Profile) { p.Output.Format = "" }, `output.format ""`},
		{"text with fields", func(p *Profile) { p.Output.Format = formatText }, "text output has no fields"},
		{"bad path", func(p *Profile) { p.Output.CostUSD = []string{"a..b"} }, `invalid path "a..b"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := base()
			tc.edit(&p)
			_, err := New(p)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
	_, err := New(base())
	require.NoError(t, err)
}

func TestOutputParsing(t *testing.T) {
	parse := func(o Output, chunks ...string) parsed {
		t.Helper()
		c := &collector{out: o}
		for _, s := range chunks {
			_, _ = c.Write([]byte(s))
		}
		res, err := c.result()
		require.NoError(t, err)
		return res
	}
	// JSON: the last object, after log noise, with costs and failures.
	gemini := Output{Format: formatJSON, SessionID: []string{"session_id", "sessionId"},
		InputTokens: []string{"stats.in", "stats.cached"}, OutputTokens: []string{"stats.out"},
		CostUSD: []string{"cost"}, Failure: []string{"error"}}
	res := parse(gemini, "loading...\n{\"x\":1}\n", `{"sessionId":"g-1","stats":{"in":10,"cached":5,"out":3},"cost":0.5,"error":null}`)
	require.Equal(t, parsed{sessionID: "g-1", usage: harness.Usage{InputTokens: 15, OutputTokens: 3, CostUSD: 0.5}, objects: 1}, res)
	require.True(t, parse(gemini, `{"error":{"message":"quota"}}`).failed)

	c := &collector{out: gemini}
	_, err := c.result()
	require.ErrorContains(t, err, "printed no result")

	// JSONL: events split across writes, an oversized line skipped, the
	// last line without a newline still read.
	jl := Output{Format: formatJSONL, SessionID: []string{"id"}, OutputTokens: []string{"n"}, Failure: []string{"ok=no"}}
	huge := `{"id":"late","n":1000,"pad":"` + strings.Repeat("x", harnesskit.MaxLine) + `"}` + "\n"
	res = parse(jl, `{"id":"s-1","n":`, "2}\n", huge, `{"n":3,"ok":"no"}`)
	require.Equal(t, parsed{sessionID: "s-1", usage: harness.Usage{OutputTokens: 5}, failed: true, objects: 2}, res)
}

func TestMCPRendering(t *testing.T) {
	servers := []harness.MCPServer{
		{Name: "fs", Command: []string{"mcp-fs", "--root", `C:\x "y"`}, Env: map[string]string{"B": "2", "A": "1\n"}},
		{Name: "docs", URL: "http://mcp.invalid/docs"},
	}
	raw, err := renderMCP(codexTOML, servers)
	require.NoError(t, err)
	require.Equal(t, `[mcp_servers."fs"]
command = "mcp-fs"
args = ["--root", "C:\\x \"y\""]
env = { "A" = "1\u000A", "B" = "2" }

[mcp_servers."docs"]
url = "http://mcp.invalid/docs"

`, string(raw))
	raw, err = renderMCP(mcpServersJSON, servers)
	require.NoError(t, err)
	require.JSONEq(t, `{"mcpServers":{"fs":{"command":"mcp-fs","args":["--root","C:\\x \"y\""],"env":{"A":"1\n","B":"2"}},
		"docs":{"type":"http","url":"http://mcp.invalid/docs"}}}`, string(raw))
	raw, err = renderMCP(opencodeJSON, servers)
	require.NoError(t, err)
	require.JSONEq(t, `{"mcp":{"fs":{"type":"local","command":["mcp-fs","--root","C:\\x \"y\""],"environment":{"A":"1\n","B":"2"},"enabled":true},
		"docs":{"type":"remote","url":"http://mcp.invalid/docs","enabled":true}}}`, string(raw))
	_, err = renderMCP(codexTOML, []harness.MCPServer{{Name: "a b", URL: "x"}})
	require.ErrorContains(t, err, "invalid MCP server name")
	_, err = renderMCP(codexTOML, []harness.MCPServer{{Name: "a"}})
	require.ErrorContains(t, err, "neither a command nor a URL")
}
