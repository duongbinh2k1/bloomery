package harnesskit

import (
	"fmt"
	"strings"
)

// Tool is one entry of a JobSpec's allowed tools. Policies name tools as
// Claude Code does (DESIGN §12.3): `Read`, `Edit`, `Bash`, `Bash(mvn *)`,
// `mcp__jira` (every tool of an MCP server) or `mcp__jira__search`. A
// harness for another CLI maps these names to that CLI's own permission
// mechanism and refuses those it cannot enforce.
type Tool struct {
	// Name is the tool ("Bash"); empty for an MCP entry.
	Name string
	// Pattern is the argument in parentheses, if any. Claude Code's legacy
	// prefix form `git:*` is read as `git *`.
	Pattern string
	// MCPServer and MCPTool name an MCP entry; MCPTool is empty for a
	// whole server.
	MCPServer string
	MCPTool   string
}

// String is the entry as a policy writes it.
func (t Tool) String() string {
	switch {
	case t.MCPServer != "" && t.MCPTool != "":
		return "mcp__" + t.MCPServer + "__" + t.MCPTool
	case t.MCPServer != "":
		return "mcp__" + t.MCPServer
	case t.Pattern != "":
		return t.Name + "(" + t.Pattern + ")"
	default:
		return t.Name
	}
}

// ParseTools parses allowed tool entries.
func ParseTools(entries []string) ([]Tool, error) {
	out := make([]Tool, 0, len(entries))
	for _, e := range entries {
		t, err := ParseTool(e)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// ParseTool parses one allowed tool entry.
func ParseTool(s string) (Tool, error) {
	if rest, ok := strings.CutPrefix(s, "mcp__"); ok {
		server, tool, _ := strings.Cut(rest, "__")
		if !SafeName(server) || (tool != "" && !SafeName(tool)) || strings.HasSuffix(rest, "__") {
			return Tool{}, fmt.Errorf("allowed tool %q: want mcp__<server> or mcp__<server>__<tool>", s)
		}
		return Tool{MCPServer: server, MCPTool: tool}, nil
	}
	name, pattern := s, ""
	if i := strings.IndexByte(s, '('); i >= 0 {
		if !strings.HasSuffix(s, ")") || i == len(s)-2 {
			return Tool{}, fmt.Errorf("allowed tool %q: want Name or Name(pattern)", s)
		}
		name, pattern = s[:i], s[i+1:len(s)-1]
		if p, ok := strings.CutSuffix(pattern, ":*"); ok {
			pattern = p + " *"
		}
	}
	if name == "" {
		return Tool{}, fmt.Errorf("allowed tool %q: empty name", s)
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return Tool{}, fmt.Errorf("allowed tool %q: a tool name has letters only", s)
		}
	}
	return Tool{Name: name, Pattern: pattern}, nil
}
