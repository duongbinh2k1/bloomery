package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// stdioUpstreamURL is the URL the gateway uses for an image server; the
// request never leaves the runner (lazyStdio carries it).
const stdioUpstreamURL = "http://stdio.invalid/"

// lazyStdio is the gateway's transport to an image server, set once the
// helper runs next to the sandbox (ADR 0076).
type lazyStdio struct {
	name string
	mu   sync.Mutex
	t    *mcp.StdioTransport
}

func (l *lazyStdio) set(t *mcp.StdioTransport) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.t = t
}

// RoundTrip implements http.RoundTripper.
func (l *lazyStdio) RoundTrip(req *http.Request) (*http.Response, error) {
	l.mu.Lock()
	t := l.t
	l.mu.Unlock()
	if t == nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("MCP server %s is not running", l.name)
	}
	return t.RoundTrip(req)
}

// close stops the helper's transport, if it was started.
func (l *lazyStdio) close() {
	l.mu.Lock()
	t := l.t
	l.t = nil
	l.mu.Unlock()
	if t != nil {
		_ = t.Close()
	}
}

// startMCPHelpers starts the task's stdio MCP servers run as images next to
// sb and connects them to the gateway (ADR 0076). A sandbox that cannot
// run helpers fails the task as unsupported before the agent starts;
// nothing is silently dropped. Credentials come from runner.yaml
// mcpServers.<name>.envFromSecrets and reach the helper only. The helper
// gets no mounts: the runner's keys and workspace stay out of it.
func (x *execution) startMCPHelpers(ctx context.Context, sb sandbox.Sandbox) error {
	if len(x.helpers) == 0 {
		return nil
	}
	att, ok := sb.(sandbox.StdioAttacher)
	for _, m := range x.spec.Agent.McpServers {
		ls := x.helpers[m.Name]
		if ls == nil {
			continue
		}
		if !ok {
			return fail("unsupported", "MCP server %s runs as image %s, but sandbox provider %s cannot run helper containers (sandbox.StdioAttacher); run the task on a runner with the docker sandbox",
				m.Name, m.Image, x.r.sandbox.Info().Name)
		}
		env := maps.Clone(m.Env)
		if env == nil {
			env = map[string]string{}
		}
		secret := x.r.cfg.MCPServers[m.Name].EnvFromSecrets
		names := make([]string, 0, len(secret))
		for k := range secret {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			v, err := x.r.host.Secret(ctx, secret[k])
			if err != nil {
				return fail("mcp_failed", "MCP server %s: %s needs secret %s on this runner: %v", m.Name, k, secret[k], err)
			}
			env[k] = v
		}
		x.system(ctx, "starting MCP server %s from %s", m.Name, m.Image)
		rw, err := att.AttachStdio(ctx, sandbox.StdioService{Name: helperName(m.Name), Image: m.Image, Command: m.Command,
			Env: env, Egress: sandbox.EgressPolicy{Allow: m.Egress}})
		if err != nil {
			return fail("mcp_failed", "MCP server %s: %v", m.Name, scrub(err, env))
		}
		ls.set(mcp.NewStdioTransport(rw))
	}
	return nil
}

// helperName is the sandbox helper name for an MCP server (lowercase
// letters, digits and hyphens, as McpServer names are).
func helperName(server string) string { return "mcp-" + server }

// scrub removes env values from an error a provider returned, in case it
// echoed its command.
func scrub(err error, env map[string]string) error {
	msg := err.Error()
	for _, v := range env {
		if len(v) >= 4 {
			msg = strings.ReplaceAll(msg, v, "[redacted]")
		}
	}
	return errors.New(msg)
}
