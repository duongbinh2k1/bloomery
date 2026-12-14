package harnesskit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func TestSkillFiles(t *testing.T) {
	files, err := SkillFiles("s", []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "./a/../SKILL.md", Data: []byte("x"), Mode: 0o644}}}})
	require.NoError(t, err)
	require.Equal(t, []sandbox.File{{Path: "s/pdf/SKILL.md", Data: []byte("x"), Mode: 0o644}}, files)
	_, err = SkillFiles("s", []harness.Skill{{Name: ".."}})
	require.ErrorContains(t, err, "invalid skill name")
	_, err = SkillFiles("s", []harness.Skill{{Name: "x", Files: []sandbox.File{{Path: "../y"}}}})
	require.ErrorContains(t, err, "escapes the skill directory")
	_, err = SkillFiles("s", []harness.Skill{{Name: "x", Files: []sandbox.File{{Path: "/etc/passwd"}}}})
	require.ErrorContains(t, err, "escapes the skill directory")
}

func TestCodexMCPEnabledTools(t *testing.T) {
	servers := []harness.MCPServer{{Name: "jira", URL: "http://jira.invalid/mcp"}, {Name: "fs", Command: []string{"mcp-fs"}}, {Name: "docs", URL: "http://docs.invalid"}}
	out, err := CodexMCPTOML(servers, map[string][]string{"jira": {"search", "get"}, "docs": nil})
	require.NoError(t, err)
	require.Equal(t, `[mcp_servers."jira"]
url = "http://jira.invalid/mcp"
enabled_tools = ["search", "get"]

[mcp_servers."fs"]
command = "mcp-fs"
args = []
enabled_tools = []

[mcp_servers."docs"]
url = "http://docs.invalid"

`, out)
}

func TestParseTool(t *testing.T) {
	cases := map[string]Tool{
		"Read":              {Name: "Read"},
		"Bash(mvn *)":       {Name: "Bash", Pattern: "mvn *"},
		"Bash(git diff:*)":  {Name: "Bash", Pattern: "git diff *"},
		"mcp__jira":         {MCPServer: "jira"},
		"mcp__jira__search": {MCPServer: "jira", MCPTool: "search"},
	}
	for in, want := range cases {
		got, err := ParseTool(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
		if in != "Bash(git diff:*)" {
			require.Equal(t, in, got.String())
		}
	}
	for _, bad := range []string{"", "Bash(", "Bash()", "Ba sh", "Read2", "mcp__", "mcp__a b", "mcp__jira__", "mcp__jira__a/b", "(x)"} {
		_, err := ParseTool(bad)
		require.Error(t, err, bad)
	}
	_, err := ParseTools([]string{"Read", "nope!"})
	require.ErrorContains(t, err, `"nope!"`)
}

func TestLines(t *testing.T) {
	var got []string
	l := &Lines{Event: func(obj map[string]any) { got = append(got, String(obj, "a.b")) }}
	huge := `{"a":{"b":"huge"},"pad":"` + strings.Repeat("x", MaxLine) + `"}` + "\n"
	for _, s := range []string{`{"a":{"b":"one"}}` + "\nnot json\n[1]\n" + `{"a":`, `{"b":"two"}}` + "\n", huge, `{"a":{"b":"last"}}`} {
		n, err := l.Write([]byte(s))
		require.NoError(t, err)
		require.Equal(t, len(s), n)
	}
	l.Flush()
	require.Equal(t, []string{"one", "two", "last"}, got)
	require.Equal(t, 3, l.Objects)

	obj := map[string]any{"n": 2.5, "neg": -1.0, "s": "x"}
	require.InDelta(t, 2.5, Number(obj, "n"), 0)
	require.Zero(t, Number(obj, "neg"))
	require.Zero(t, Number(obj, "s"))
	require.Empty(t, String(obj, "n"))
	_, ok := Lookup(obj, "s.x")
	require.False(t, ok)
}

func TestPricing(t *testing.T) {
	p := Pricing{Input: 0.3, CachedInput: 0.006, Output: 1.2}
	// 1000 fresh input, 9000 cached, 500 output.
	require.InDelta(t, (1000*0.3+9000*0.006+500*1.2)/1e6, p.Cost(10000, 9000, 500), 1e-12)
	require.InDelta(t, 10*0.006/1e6, p.Cost(10, 50, 0), 1e-12, "cached never exceeds input")
	require.NoError(t, Model{ContextWindow: 1, Pricing: &p}.Validate())
	require.Error(t, Model{ContextWindow: -1}.Validate())
	require.Error(t, Model{Pricing: &Pricing{Output: -1}}.Validate())
}

func TestStderrKeepsTheTailAndPassesOn(t *testing.T) {
	var all strings.Builder
	s := &Stderr{W: &all}
	_, _ = s.Write([]byte("Error: {\"error\":{\"message\":\"Budget has been exceeded! Max budget: 0.1\",\"type\":\"budget_exceeded\"}}\n"))
	require.True(t, s.BudgetRefusal())
	_, _ = s.Write([]byte(strings.Repeat("x", maxStderrTail)))
	require.False(t, s.BudgetRefusal(), "only the last 16 KiB is kept")
	require.Len(t, s.tail, maxStderrTail)
	require.Contains(t, all.String(), "Budget has been exceeded", "everything reaches W")

	quiet := &Stderr{}
	n, err := quiet.Write([]byte("rate limited, retrying"))
	require.NoError(t, err)
	require.Equal(t, 22, n)
	require.False(t, quiet.BudgetRefusal())
}
