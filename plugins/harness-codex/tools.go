package harnesscodex

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
)

// Codex has no tool allowlist flag. It does run PreToolUse hooks, given
// the tool's name the way Claude Code names it (`Bash` for every shell
// command, `apply_patch` for edits, `mcp__<server>__<tool>`), and a hook
// that exits 2 blocks the call. With allowed tools set, the harness
// installs one hook that blocks every tool not allowed, and restricts each
// MCP server to its allowed tools in config.toml (`enabled_tools`).
//
// An `apply_patch` heredoc the model runs in the shell (as it does for a
// model Codex has no metadata for) reaches the hook twice: as Bash, then,
// once Codex has taken it out of the shell, as apply_patch. Both must be
// allowed for the edit to happen.
//
// Codex tool names, by the policy name that allows them.
var codexTools = map[string][]string{
	"Bash":      {"Bash"},
	"Edit":      {"apply_patch"},
	"Write":     {"apply_patch"},
	"MultiEdit": {"apply_patch"},
	"Read":      {"view_image"},
	"WebSearch": {"web_search"},
	"TodoWrite": {"update_plan"},
	// Codex reads, lists and searches files through its shell, fetches
	// nothing itself, and reads skills as instructions: these allow no
	// tool of their own.
	"Glob":     nil,
	"Grep":     nil,
	"LS":       nil,
	"WebFetch": nil,
	"Skill":    nil,
}

// toolPolicy is what allowed tools become for Codex.
type toolPolicy struct {
	// restricted is false when the JobSpec sets no allowed tools.
	restricted bool
	// allow lists the tool names (and mcp__<server>__* patterns) the hook
	// lets through, sorted.
	allow []string
	// mcpTools is the enabled_tools of each MCP server (nil: no
	// restriction; a nil list: every tool of that server).
	mcpTools map[string][]string
	// webSearch is whether Codex's web search may stay on.
	webSearch bool
	// notes are told to the run log.
	notes []string
}

// mapTools maps allowed tool entries to Codex, refusing what Codex
// cannot enforce.
func mapTools(entries []string) (toolPolicy, error) {
	if len(entries) == 0 {
		return toolPolicy{webSearch: true}, nil
	}
	tools, err := harnesskit.ParseTools(entries)
	if err != nil {
		return toolPolicy{}, err
	}
	p := toolPolicy{restricted: true, mcpTools: map[string][]string{}}
	allow := map[string]bool{}
	for _, t := range tools {
		switch {
		case t.MCPServer != "" && t.MCPTool == "":
			p.mcpTools[t.MCPServer] = nil
			allow["mcp__"+t.MCPServer+"__*"] = true
		case t.MCPServer != "":
			if list, ok := p.mcpTools[t.MCPServer]; !ok || list != nil {
				p.mcpTools[t.MCPServer] = append(list, t.MCPTool)
			}
			allow[t.String()] = true
		case t.Pattern != "":
			return toolPolicy{}, fmt.Errorf("allowed tool %q: Codex has no per-command or per-path permissions, so the pattern cannot be enforced; allow %s, or use a harness that can (opencode)", t, t.Name)
		default:
			names, known := codexTools[t.Name]
			if !known {
				return toolPolicy{}, fmt.Errorf("allowed tool %q: Codex has no such tool", t)
			}
			for _, n := range names {
				allow[n] = true
			}
		}
	}
	p.webSearch = allow["web_search"]
	for n := range allow {
		p.allow = append(p.allow, n)
	}
	slices.Sort(p.allow)
	if !allow["Bash"] {
		// For a model Codex has no metadata for, edits are apply_patch
		// commands in the shell too: the hook sees Bash first.
		p.notes = append(p.notes, "codex: Bash is not allowed, so the agent can neither read nor change files: Codex does both through its shell")
	}
	return p, nil
}

// hookCommand is the PreToolUse hook: it reads the tool name from the
// event on stdin and blocks (exit 2) every tool not in allow. It needs
// only sh and sed. Allowed names are [A-Za-z0-9._-] with an optional
// trailing `*`, safe as case patterns.
func hookCommand(allow []string) string {
	pattern := "__bloomery_none__"
	if len(allow) > 0 {
		pattern = strings.Join(allow, "|")
	}
	return `t=$(sed -n 's/.*"tool_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1); ` +
		`case "$t" in ` + pattern + `) exit 0 ;; esac; ` +
		`echo "Bloomery policy does not allow the tool $t here. Allowed: ` + strings.Join(allow, ", ") + `" >&2; exit 2`
}

// hooksJSON is CODEX_HOME/hooks.json with the hook for every tool.
func hooksJSON(allow []string) ([]byte, error) {
	return json.MarshalIndent(map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": ".*", "hooks": []any{map[string]any{"type": "command", "command": hookCommand(allow)}}},
	}}}, "", "  ")
}
