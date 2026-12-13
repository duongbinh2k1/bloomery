package harnesscli

import (
	"encoding/json"
	"fmt"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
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
	switch format {
	case mcpServersJSON:
		return harnesskit.MCPServersJSON(servers)
	case codexTOML:
		s, err := harnesskit.CodexMCPTOML(servers, nil)
		return []byte(s), err
	case opencodeJSON:
		mcp, err := harnesskit.OpenCodeMCP(servers)
		if err != nil {
			return nil, err
		}
		return json.MarshalIndent(map[string]any{"mcp": mcp}, "", "  ")
	default:
		return nil, fmt.Errorf("unknown MCP format %q", format)
	}
}
