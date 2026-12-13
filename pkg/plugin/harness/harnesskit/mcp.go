package harnesskit

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// CheckMCPServers refuses servers whose name is unsafe or that have
// neither a command nor a URL.
func CheckMCPServers(servers []harness.MCPServer) error {
	for _, s := range servers {
		if !SafeName(s.Name) {
			return fmt.Errorf("invalid MCP server name %q", s.Name)
		}
		if s.URL == "" && len(s.Command) == 0 {
			return fmt.Errorf("MCP server %s has neither a command nor a URL", s.Name)
		}
	}
	return nil
}

// MCPServersJSON is {"mcpServers": {name: {...}}}, read by Claude Code,
// Cursor and others.
func MCPServersJSON(servers []harness.MCPServer) ([]byte, error) {
	if err := CheckMCPServers(servers); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, s := range servers {
		if s.URL != "" {
			out[s.Name] = map[string]any{"type": "http", "url": s.URL}
			continue
		}
		e := map[string]any{"command": s.Command[0], "args": s.Command[1:]}
		if len(s.Env) > 0 {
			e["env"] = s.Env
		}
		out[s.Name] = e
	}
	return json.MarshalIndent(map[string]any{"mcpServers": out}, "", "  ")
}

// OpenCodeMCP is the value of OpenCode's "mcp" setting: {name: {"type":
// "local"|"remote", ...}}; a local server's command is one array.
func OpenCodeMCP(servers []harness.MCPServer) (map[string]any, error) {
	if err := CheckMCPServers(servers); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, s := range servers {
		if s.URL != "" {
			out[s.Name] = map[string]any{"type": "remote", "url": s.URL, "enabled": true}
			continue
		}
		e := map[string]any{"type": "local", "command": s.Command, "enabled": true}
		if len(s.Env) > 0 {
			e["environment"] = s.Env
		}
		out[s.Name] = e
	}
	return out, nil
}

// CodexMCPTOML is Codex's config.toml with one [mcp_servers.<name>] table
// per server. A nil tools map leaves every tool enabled. Otherwise each
// server is restricted to the tools the map lists for it (`enabled_tools`):
// a server the map does not name gets none, and one it names with a nil
// list keeps all of them.
func CodexMCPTOML(servers []harness.MCPServer, tools map[string][]string) (string, error) {
	if err := CheckMCPServers(servers); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range servers {
		fmt.Fprintf(&b, "[mcp_servers.%s]\n", TOMLString(s.Name))
		if s.URL != "" {
			fmt.Fprintf(&b, "url = %s\n", TOMLString(s.URL))
		} else {
			fmt.Fprintf(&b, "command = %s\n", TOMLString(s.Command[0]))
			fmt.Fprintf(&b, "args = %s\n", TOMLArray(s.Command[1:]))
			if len(s.Env) > 0 {
				keys := slices.Sorted(maps.Keys(s.Env))
				pairs := make([]string, 0, len(keys))
				for _, k := range keys {
					pairs = append(pairs, TOMLString(k)+" = "+TOMLString(s.Env[k]))
				}
				fmt.Fprintf(&b, "env = { %s }\n", strings.Join(pairs, ", "))
			}
		}
		if list, listed := tools[s.Name]; tools != nil && (!listed || list != nil) {
			fmt.Fprintf(&b, "enabled_tools = %s\n", TOMLArray(list))
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// TOMLString is a TOML basic string.
func TOMLString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TOMLArray is a TOML array of basic strings.
func TOMLArray(items []string) string {
	q := make([]string, 0, len(items))
	for _, s := range items {
		q = append(q, TOMLString(s))
	}
	return "[" + strings.Join(q, ", ") + "]"
}
