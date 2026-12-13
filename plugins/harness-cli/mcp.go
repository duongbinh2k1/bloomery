package harnesscli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// MCP configuration formats.
const (
	// mcpServersJSON is {"mcpServers": {name: {...}}}, read by Claude Code,
	// Cursor and others.
	mcpServersJSON = "mcpServers"
	// codexTOML is Codex's config.toml with [mcp_servers.<name>] tables.
	codexTOML = "codex"
	// opencodeJSON is OpenCode's opencode.json with an "mcp" object.
	opencodeJSON = "opencode"
)

var mcpFormats = []string{mcpServersJSON, codexTOML, opencodeJSON}

// renderMCP writes the servers in the profile's format.
func renderMCP(format string, servers []harness.MCPServer) ([]byte, error) {
	for _, s := range servers {
		if !safeName(s.Name) {
			return nil, fmt.Errorf("invalid MCP server name %q", s.Name)
		}
		if s.URL == "" && len(s.Command) == 0 {
			return nil, fmt.Errorf("MCP server %s has neither a command nor a URL", s.Name)
		}
	}
	switch format {
	case mcpServersJSON:
		return mcpJSON(servers)
	case codexTOML:
		return []byte(mcpTOML(servers)), nil
	case opencodeJSON:
		return mcpOpenCode(servers)
	default:
		return nil, fmt.Errorf("unknown MCP format %q", format)
	}
}

func mcpJSON(servers []harness.MCPServer) ([]byte, error) {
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

// mcpOpenCode is {"mcp": {name: {"type": "local"|"remote", ...}}}; a local
// server's command is one array.
func mcpOpenCode(servers []harness.MCPServer) ([]byte, error) {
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
	return json.MarshalIndent(map[string]any{"mcp": out}, "", "  ")
}

func mcpTOML(servers []harness.MCPServer) string {
	var b strings.Builder
	for _, s := range servers {
		fmt.Fprintf(&b, "[mcp_servers.%s]\n", tomlString(s.Name))
		if s.URL != "" {
			fmt.Fprintf(&b, "url = %s\n\n", tomlString(s.URL))
			continue
		}
		fmt.Fprintf(&b, "command = %s\n", tomlString(s.Command[0]))
		args := make([]string, 0, len(s.Command)-1)
		for _, a := range s.Command[1:] {
			args = append(args, tomlString(a))
		}
		fmt.Fprintf(&b, "args = [%s]\n", strings.Join(args, ", "))
		if len(s.Env) > 0 {
			keys := make([]string, 0, len(s.Env))
			for k := range s.Env {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			pairs := make([]string, 0, len(keys))
			for _, k := range keys {
				pairs = append(pairs, tomlString(k)+" = "+tomlString(s.Env[k]))
			}
			fmt.Fprintf(&b, "env = { %s }\n", strings.Join(pairs, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// tomlString is a TOML basic string.
func tomlString(s string) string {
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

func safeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if r != '-' && r != '_' && r != '.' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
