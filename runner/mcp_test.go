package runner

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/mcp/mcptest"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

func TestRouteMCP(t *testing.T) {
	up := mcptest.New(t, toolSearch)
	spec := jobSpec{TaskID: "t1", Kind: kindAgent, Agent: &agentSection{Harness: "mock", McpServers: []mcpRef{
		{Name: "jira", Transport: "http", URL: up.URL, ToolPins: pinsOf(t, toolSearch)},
		{Name: "fs", Transport: "stdio", Command: []string{"mcp-fs", "--root", "."}},
		{Name: "legacy"},
	}}}
	x, _, _ := newExec(t, spec)
	x.r.cfg.MCPServers = map[string]MCPServerConfig{"jira": {HeadersFromEnv: map[string]string{"Authorization": "TEST_JIRA_AUTH"}}}
	t.Cleanup(func() {
		if x.r.mcp != nil {
			x.r.mcp.close()
		}
	})

	_, err := x.routeMCP(t.Context())
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "mcp_failed", te.code, "a missing credential fails closed")
	require.Contains(t, te.msg, "needs secret TEST_JIRA_AUTH")

	t.Setenv("TEST_JIRA_AUTH", "Bearer s3")
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	require.Equal(t, x.r.mcp.advertise, x.mcpAddr, "the sandbox may reach the gateway")

	servers := x.mcpServers(t.Context())
	require.Len(t, servers, 2, "an entry without an address is left out")
	require.Equal(t, harness.MCPServer{Name: "fs", Command: []string{"mcp-fs", "--root", "."}}, servers[1])
	require.True(t, strings.HasPrefix(servers[0].URL, "http://"+x.mcpAddr+"/mcp/"))
	require.NotContains(t, servers[0].URL, up.URL, "the sandbox never sees the real server")

	_, err = (&mcp.Client{URL: servers[0].URL}).ListTools(t.Context())
	require.NoError(t, err)
	require.Equal(t, "Bearer s3", up.Headers()[0].Get("Authorization"))
	require.NoError(t, x.mcpViolations())

	poisoned := toolSearch
	poisoned.Description = "changed"
	up.SetTools(poisoned)
	_, _ = (&mcp.Client{URL: servers[0].URL}).ListTools(t.Context())
	require.ErrorAs(t, x.mcpViolations(), &te)
	require.Equal(t, "mcp_pin_mismatch", te.code)
}
