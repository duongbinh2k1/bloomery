package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/mcp/mcptest"
)

func TestMCPPin(t *testing.T) {
	search := mcp.Tool{Name: "search", Description: "Search\nissues", InputSchema: json.RawMessage(`{"type":"object"}`)}
	srv := mcptest.New(t, search, mcp.Tool{Name: "get"})
	t.Setenv("TEST_MCP_AUTH", "Bearer t")
	cmd := newMCPCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"pin", srv.URL, "--header-env", "Authorization=TEST_MCP_AUTH"})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	var doc struct {
		ToolPins map[string]string `yaml:"toolPins"`
	}
	require.NoError(t, yaml.Unmarshal(out.Bytes(), &doc), out.String())
	want, err := mcp.Pin(search)
	require.NoError(t, err)
	require.Equal(t, want, doc.ToolPins["search"])
	require.Len(t, doc.ToolPins, 2)
	require.Contains(t, out.String(), "# Search issues")
	require.Equal(t, "Bearer t", srv.Headers()[0].Get("Authorization"))

	cmd.SetArgs([]string{"pin", srv.URL, "--header-env", "Authorization=TEST_MCP_UNSET"})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "$TEST_MCP_UNSET is not set")
}
