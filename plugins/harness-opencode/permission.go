package harnessopencode

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// OpenCode decides every tool call from its `permission` setting: rules
// of permission name (or a tool name pattern) and, for bash, command
// patterns, each "allow", "ask" or "deny"; the last matching rule wins.
// It splits a shell line into its commands and checks each one, so
// `go test ./... && curl x` is denied under `go test *`.
//
// OpenCode permission names, by the policy name that allows them.
var permissions = map[string][]string{
	"Read":         {"read"},
	"Edit":         {"edit"},
	"Write":        {"edit"},
	"MultiEdit":    {"edit"},
	"NotebookEdit": {"edit"},
	"Glob":         {"glob"},
	"Grep":         {"grep"},
	"LS":           {"list"},
	"Bash":         {"bash"},
	"WebFetch":     {"webfetch"},
	"WebSearch":    {"websearch", "codesearch"},
	"TodoWrite":    {"todowrite", "todoread"},
	"Task":         {"task"},
	"Skill":        {"skill"},
}

// known are the permission names given an explicit rule when tools are
// restricted, so no other configuration source (a repository's own
// opencode.json) can allow one by merging into the setting.
var known = []string{"read", "edit", "glob", "grep", "list", "bash", "task", "skill", "lsp", "todoread", "todowrite",
	"webfetch", "websearch", "codesearch", "external_directory", "doom_loop", "question"}

// rule is one key of an ordered JSON object.
type rule struct {
	key string
	val any
}

// ordered is a JSON object whose keys keep their order: OpenCode applies
// permission rules in order.
type ordered []rule

func (o ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, r := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(r.key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(r.val)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// permission maps allowed tool entries to OpenCode's permission setting:
// nil when the JobSpec sets none. Everything not allowed is denied.
func permission(entries []string) (ordered, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	tools, err := harnesskit.ParseTools(entries)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	var commands []string
	var mcp []string
	allBash := false
	for _, t := range tools {
		switch {
		case t.MCPServer != "":
			// OpenCode names an MCP tool <server>_<tool>.
			name := t.MCPServer + "_*"
			if t.MCPTool != "" {
				name = t.MCPServer + "_" + t.MCPTool
			}
			mcp = append(mcp, name)
		case t.Name == "Bash" && t.Pattern != "":
			commands = append(commands, t.Pattern)
		case t.Pattern != "":
			return nil, fmt.Errorf("allowed tool %q: only Bash takes a pattern on OpenCode; allow %s", t, t.Name)
		default:
			names, ok := permissions[t.Name]
			if !ok {
				return nil, fmt.Errorf("allowed tool %q: OpenCode has no such tool", t)
			}
			for _, n := range names {
				allowed[n] = true
			}
			allBash = allBash || t.Name == "Bash"
		}
	}
	out := ordered{{"*", "deny"}}
	for _, name := range known {
		switch {
		case name == "bash" && !allBash && len(commands) > 0:
			bash := ordered{{"*", "deny"}}
			for _, c := range commands {
				bash = append(bash, rule{c, "allow"})
			}
			out = append(out, rule{"bash", bash})
		case allowed[name]:
			out = append(out, rule{name, "allow"})
		default:
			out = append(out, rule{name, "deny"})
		}
	}
	for _, name := range mcp {
		out = append(out, rule{name, "allow"})
	}
	return out, nil
}
