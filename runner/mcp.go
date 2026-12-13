package runner

import (
	"context"
	"net/http"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// mcpRef is a JobSpec agent.mcpServers entry (ADR 0025).
type mcpRef struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	URL       string            `json:"url"`
	Command   []string          `json:"command"`
	ToolPins  map[string]string `json:"toolPins"`
	// Digest is the McpServer spec digest the run snapshot froze (ADR 0049).
	Digest string `json:"digest"`
	// Image, Env and Egress describe a stdio server run as a helper next
	// to the sandbox (ADR 0076).
	Image  string            `json:"image"`
	Env    map[string]string `json:"env"`
	Egress []string          `json:"egress"`
}

// source is what the attestation records the server came from (ADR 0076):
// the URL of an http server, the image of an image server; a stdio command
// has none.
func (m mcpRef) source() string {
	switch {
	case m.Transport == "http":
		return m.URL
	case m.Image != "":
		return m.Image
	}
	return ""
}

// viaGateway reports whether the agent reaches the server through the
// runner's gateway: http servers and stdio servers run as images.
func (m mcpRef) viaGateway() bool { return m.Transport == "http" || m.Image != "" }

// routeMCP registers the task's http and image MCP servers with the
// gateway, with the credentials this runner holds for http servers. Image
// servers are started once the sandbox exists (startMCPHelpers). It
// returns the release func.
func (x *execution) routeMCP(ctx context.Context) (func(), error) {
	a := x.spec.Agent
	if a == nil { // agent tasks, and integrate tasks under agentFix (ADR 0047)
		return func() {}, nil
	}
	ups := map[string]mcpUpstream{}
	for _, m := range a.McpServers {
		if m.Transport == "stdio" && m.Image != "" {
			ls := &lazyStdio{name: m.Name}
			if x.helpers == nil {
				x.helpers = map[string]*lazyStdio{}
			}
			x.helpers[m.Name] = ls
			ups[m.Name] = mcpUpstream{URL: stdioUpstreamURL, Transport: ls, Pins: m.ToolPins}
			continue
		}
		if m.Transport != "http" {
			continue
		}
		h := http.Header{}
		for name, env := range x.r.cfg.MCPServers[m.Name].HeadersFromEnv {
			v, err := x.r.host.Secret(ctx, env)
			if err != nil {
				return nil, fail("mcp_failed", "MCP server %s: header %s needs secret %s on this runner: %v", m.Name, name, env, err)
			}
			h.Set(name, v)
		}
		ups[m.Name] = mcpUpstream{URL: m.URL, Headers: h, Pins: m.ToolPins}
	}
	if k := x.spec.Knowledge; k != nil && k.Search != nil {
		ups[KnowledgeMCPServer] = mcpUpstream{Local: x.knowledgeMCP()}
	}
	if len(ups) == 0 {
		return func() {}, nil
	}
	g, err := x.r.mcpGateway(ctx)
	if err != nil {
		return nil, fail("mcp_failed", "%v", err)
	}
	route, base, release, err := g.register(ups)
	if err != nil {
		return nil, fail("mcp_failed", "%v", err)
	}
	x.mcp, x.mcpBase, x.mcpAddr = route, base, g.advertise
	return func() {
		release()
		for _, ls := range x.helpers {
			ls.close()
		}
	}, nil
}

// mcpServers is the harness's MCP configuration: http and image servers
// through the gateway, stdio commands run in the sandbox as declared.
func (x *execution) mcpServers(ctx context.Context) []harness.MCPServer {
	var out []harness.MCPServer
	for _, m := range x.spec.Agent.McpServers {
		switch {
		case m.viaGateway() && x.mcpBase != "":
			out = append(out, harness.MCPServer{Name: m.Name, URL: x.mcpBase + m.Name})
		case m.Transport == "stdio" && m.Image == "" && len(m.Command) > 0:
			out = append(out, harness.MCPServer{Name: m.Name, Command: m.Command})
		default:
			x.system(ctx, "MCP server %s: no address in the JobSpec; not configured", m.Name)
		}
	}
	if k := x.spec.Knowledge; k != nil && k.Search != nil && x.mcpBase != "" {
		out = append(out, harness.MCPServer{Name: KnowledgeMCPServer, URL: x.mcpBase + KnowledgeMCPServer})
	}
	return out
}

// mcpViolations fails the task when the gateway refused a tool or saw the
// server's tools change: the work may have been steered by them.
func (x *execution) mcpViolations() error {
	if x.mcp == nil {
		return nil
	}
	v, _ := x.mcp.report()
	if len(v) == 0 {
		return nil
	}
	return fail(mcp.TaskErrorPinMismatch, "%s", strings.Join(v, "; "))
}
