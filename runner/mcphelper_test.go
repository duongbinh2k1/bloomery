package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/mcp/mcptest"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// stdioBox is a sandbox that runs helpers in process (mcptest servers).
type stdioBox struct {
	sandbox.Sandbox
	srv      *mcptest.Server
	attached []sandbox.StdioService
	err      error
}

func (b *stdioBox) AttachStdio(_ context.Context, svc sandbox.StdioService) (io.ReadWriteCloser, error) {
	b.attached = append(b.attached, svc)
	if b.err != nil {
		return nil, b.err
	}
	return b.srv.Stdio(), nil
}

const helperImage = "ghcr.io/acme/mcp-gh@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func imageSpec() jobSpec {
	return jobSpec{TaskID: "t1", Kind: kindAgent, Agent: &agentSection{Harness: "mock", McpServers: []mcpRef{
		{Name: "gh", Transport: "stdio", Image: helperImage, Command: []string{"stdio"},
			Env: map[string]string{"GITHUB_HOST": "github.com"}, Egress: []string{"api.github.com:443"}},
	}}}
}

// ADR 0076: an image server runs next to the sandbox; the agent reaches it
// through the gateway, where tool pins apply; its credential comes from
// the runner's secrets and reaches the helper only.
func TestMCPImageServerThroughGateway(t *testing.T) {
	spec := imageSpec()
	spec.Agent.McpServers[0].ToolPins = pinsOf(t, toolSearch)
	x, sb, _ := newExec(t, spec)
	x.r.cfg.MCPServers = map[string]MCPServerConfig{"gh": {EnvFromSecrets: map[string]string{"GITHUB_TOKEN": "TEST_GH_MCP_TOKEN"}}}
	t.Cleanup(func() {
		if x.r.mcp != nil {
			x.r.mcp.close()
		}
	})
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	box := &stdioBox{Sandbox: sb, srv: mcptest.NewStdio(toolSearch)}

	var te *taskError
	require.ErrorAs(t, x.startMCPHelpers(t.Context(), box), &te)
	require.Equal(t, "mcp_failed", te.code, "a missing credential fails closed")
	require.Contains(t, te.msg, "needs secret TEST_GH_MCP_TOKEN")

	t.Setenv("TEST_GH_MCP_TOKEN", "ghs-helper-secret")
	box.attached = nil
	require.NoError(t, x.startMCPHelpers(t.Context(), box))
	require.Len(t, box.attached, 1)
	svc := box.attached[0]
	require.Equal(t, sandbox.StdioService{Name: "mcp-gh", Image: helperImage, Command: []string{"stdio"},
		Env:    map[string]string{"GITHUB_HOST": "github.com", "GITHUB_TOKEN": "ghs-helper-secret"},
		Egress: sandbox.EgressPolicy{Allow: []string{"api.github.com:443"}}}, svc)

	servers := x.mcpServers(t.Context())
	require.Len(t, servers, 1)
	require.True(t, strings.HasPrefix(servers[0].URL, "http://"+x.mcpAddr+"/mcp/"), "the agent reaches it through the gateway")
	require.Empty(t, servers[0].Command, "nothing runs in the sandbox")
	require.Equal(t, helperImage, spec.Agent.McpServers[0].source(), "the attestation names the image")

	c := &mcp.Client{URL: servers[0].URL}
	tools, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.Len(t, tools, 1)
	_, err = c.CallTool(t.Context(), "search", map[string]any{})
	require.NoError(t, err)
	require.NoError(t, x.mcpViolations())

	_, err = c.CallTool(t.Context(), "delete_repo", map[string]any{})
	require.Error(t, err, "a tool outside the pins is refused at the gateway")
	require.ErrorAs(t, x.mcpViolations(), &te)
	require.Equal(t, mcp.TaskErrorPinMismatch, te.code)
}

// ADR 0076: a provider that cannot run helpers fails the task as
// unsupported before the agent starts, never drops the server silently.
func TestMCPImageServerNeedsStdioAttacher(t *testing.T) {
	x, sb, _ := newExec(t, imageSpec())
	t.Cleanup(func() {
		if x.r.mcp != nil {
			x.r.mcp.close()
		}
	})
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	_, ok := sb.(sandbox.StdioAttacher)
	require.False(t, ok, "the process sandbox runs no helpers")
	var te *taskError
	require.ErrorAs(t, x.startMCPHelpers(t.Context(), sb), &te)
	require.Equal(t, "unsupported", te.code)
	require.Contains(t, te.msg, "MCP server gh runs as image "+helperImage)
	require.Contains(t, te.msg, "cannot run helper containers")
}

// A provider error that echoes the helper's environment does not carry a
// credential into the task error.
func TestMCPImageServerErrorIsScrubbed(t *testing.T) {
	x, sb, _ := newExec(t, imageSpec())
	x.r.cfg.MCPServers = map[string]MCPServerConfig{"gh": {EnvFromSecrets: map[string]string{"GITHUB_TOKEN": "TEST_GH_MCP_TOKEN"}}}
	t.Setenv("TEST_GH_MCP_TOKEN", "ghs-helper-secret")
	t.Cleanup(func() {
		if x.r.mcp != nil {
			x.r.mcp.close()
		}
	})
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	box := &stdioBox{Sandbox: sb, err: io.ErrUnexpectedEOF}
	box.err = &echoErr{"docker create -e GITHUB_TOKEN=ghs-helper-secret failed"}
	var te *taskError
	require.ErrorAs(t, x.startMCPHelpers(t.Context(), box), &te)
	require.Equal(t, "mcp_failed", te.code)
	require.NotContains(t, te.msg, "ghs-helper-secret")
	require.Contains(t, te.msg, "[redacted]")
}

type echoErr struct{ s string }

func (e *echoErr) Error() string { return e.s }

// CLAUDE.md: the runner's signing key never reaches a helper. A
// StdioService has no field for a host path, and the runner gives it only
// the server's reviewed env and its own secrets.
func TestKeyNeverInsideStdioHelpers(t *testing.T) {
	fields := []string{}
	ty := reflect.TypeFor[sandbox.StdioService]()
	for i := range ty.NumField() {
		fields = append(fields, ty.Field(i).Name)
	}
	require.Equal(t, []string{"Name", "Image", "Command", "Env", "Egress"}, fields,
		"a new field may carry a host path into a helper: check it never holds the runner's key")

	dir := t.TempDir()
	c, err := baseConfig(dir).withDefaults()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(c.KeyFile), 0o700))
	require.NoError(t, os.WriteFile(c.KeyFile, []byte("runner-private-key"), 0o600))
	x, sb, _ := newExec(t, imageSpec())
	x.r.cfg = c
	t.Cleanup(func() {
		if x.r.mcp != nil {
			x.r.mcp.close()
		}
	})
	release, err := x.routeMCP(t.Context())
	require.NoError(t, err)
	defer release()
	box := &stdioBox{Sandbox: sb, srv: mcptest.NewStdio(toolSearch)}
	require.NoError(t, x.startMCPHelpers(t.Context(), box))
	for _, svc := range box.attached {
		for k, v := range svc.Env {
			require.NotContains(t, v, "runner-private-key", k)
			require.NotContains(t, v, c.KeyFile, k)
			require.NotContains(t, v, filepath.Dir(c.KeyFile), k)
		}
		require.NotContains(t, strings.Join(svc.Command, " "), c.KeyFile)
	}
}
