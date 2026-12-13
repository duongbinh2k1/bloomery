package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

// MCPGatewayConfig places the runner's MCP gateway (ADR 0025). Sandboxes
// reach remote MCP servers only through it: it holds the credentials,
// checks tool pins and counts calls.
type MCPGatewayConfig struct {
	// Listen is the gateway's address (default 127.0.0.1:0).
	Listen string `yaml:"listen"`
	// Advertise is host:port as sandboxes reach it (default: the listen
	// address). Container sandboxes need a host address, e.g.
	// host.docker.internal:7790 with listen 0.0.0.0:7790.
	Advertise string `yaml:"advertise"`
}

// MCPServerConfig holds what the runner adds to calls to one MCP server.
type MCPServerConfig struct {
	// HeadersFromEnv maps a header name to the environment variable that
	// holds its value, e.g. Authorization: JIRA_AUTH.
	HeadersFromEnv map[string]string `yaml:"headersFromEnv"`
	// EnvFromSecrets maps a variable of a stdio server run as an image to
	// the secret that holds its value, e.g. GITHUB_TOKEN: GH_MCP_TOKEN. The
	// value reaches the helper container only (ADR 0076).
	EnvFromSecrets map[string]string `yaml:"envFromSecrets"`
}

// Gateway limits.
const (
	mcpMaxRequestBytes  = 4 << 20
	mcpMaxResponseBytes = 16 << 20
	mcpPathPrefix       = "/mcp/"
)

// mcpGateway serves /mcp/<task token>/<server> for the tasks it routes.
type mcpGateway struct {
	advertise string
	srv       *http.Server
	ln        net.Listener
	client    *http.Client
	log       *slog.Logger

	mu     sync.Mutex
	routes map[string]*mcpRoute
}

// mcpUpstream is one MCP server a task may use.
type mcpUpstream struct {
	URL     string
	Headers http.Header
	// Pins are the reviewed tools (name → mcp.Pin); empty: not pinned.
	Pins map[string]string
	// Local serves the server inside the runner instead of forwarding to
	// URL (the builtin bloomery-knowledge server).
	Local http.Handler
	// Transport carries requests to a stdio server run as an image (ADR
	// 0076) instead of the network.
	Transport http.RoundTripper
}

// mcpRoute is one task's servers and what the gateway saw.
type mcpRoute struct {
	servers map[string]mcpUpstream

	mu         sync.Mutex
	violations []string
	calls      map[[2]string]*evidence.MCPCalls
}

func startMCPGateway(ctx context.Context, cfg MCPGatewayConfig, log *slog.Logger) (*mcpGateway, error) {
	listen := cfg.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("mcp gateway: listen %s: %w", listen, err)
	}
	g := &mcpGateway{advertise: cfg.Advertise, ln: ln, log: log, routes: map[string]*mcpRoute{},
		client: &http.Client{Timeout: 10 * time.Minute}}
	if g.advertise == "" {
		g.advertise = ln.Addr().String()
	}
	g.srv = &http.Server{Handler: g, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := g.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("mcp gateway stopped", "error", err)
		}
	}()
	return g, nil
}

func (g *mcpGateway) close() { _ = g.srv.Close() }

// register routes servers for one task and returns the route and the base
// URL its sandbox uses (base + server name).
func (g *mcpGateway) register(servers map[string]mcpUpstream) (*mcpRoute, string, func(), error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, "", nil, fmt.Errorf("mcp gateway: token: %w", err)
	}
	token := hex.EncodeToString(b[:])
	r := &mcpRoute{servers: servers, calls: map[[2]string]*evidence.MCPCalls{}}
	g.mu.Lock()
	g.routes[token] = r
	g.mu.Unlock()
	return r, "http://" + g.advertise + mcpPathPrefix + token + "/", func() {
		g.mu.Lock()
		delete(g.routes, token)
		g.mu.Unlock()
	}, nil
}

func (g *mcpGateway) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	token, name, ok := strings.Cut(strings.TrimPrefix(req.URL.Path, mcpPathPrefix), "/")
	g.mu.Lock()
	route := g.routes[token]
	g.mu.Unlock()
	if !strings.HasPrefix(req.URL.Path, mcpPathPrefix) || !ok || route == nil {
		http.NotFound(w, req)
		return
	}
	up, ok := route.servers[name]
	if !ok {
		http.NotFound(w, req)
		return
	}
	if up.Local != nil {
		req.Body = http.MaxBytesReader(w, req.Body, mcpMaxRequestBytes)
		up.Local.ServeHTTP(w, req)
		return
	}
	route.serve(req.Context(), w, req, g, name, up)
}

// serve forwards one request, refusing calls to unreviewed tools and
// answers that list tools whose pins changed.
func (r *mcpRoute) serve(ctx context.Context, w http.ResponseWriter, req *http.Request, g *mcpGateway, name string, up mcpUpstream) {
	var body []byte
	pending := map[string]string{} // request id → method (tools/list, tools/call)
	tools := map[string]string{}   // request id → tool called
	if req.Method == http.MethodPost {
		var err error
		if body, err = io.ReadAll(io.LimitReader(req.Body, mcpMaxRequestBytes+1)); err != nil || len(body) > mcpMaxRequestBytes {
			http.Error(w, "request too large or unreadable", http.StatusRequestEntityTooLarge)
			return
		}
		msgs, _, err := mcp.ParseBody(body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, m := range msgs {
			switch m.Method {
			case "tools/list":
				pending[string(m.ID)] = m.Method
			case "tools/call":
				var p mcp.ToolCallParams
				_ = json.Unmarshal(m.Params, &p)
				if len(up.Pins) > 0 && up.Pins[p.Name] == "" {
					r.violation("%s: the agent called %q, which is not among the server's reviewed tools", name, p.Name)
					r.count(name, p.Name, false)
					refuse(w, m.ID, fmt.Sprintf("tool %q of MCP server %s is not reviewed (toolPins)", p.Name, name))
					return
				}
				pending[string(m.ID)], tools[string(m.ID)] = m.Method, p.Name
			}
		}
	}
	out, err := http.NewRequestWithContext(ctx, req.Method, up.URL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "bad upstream", http.StatusBadGateway)
		return
	}
	for _, h := range []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id"} {
		if v := req.Header.Values(h); len(v) > 0 {
			out.Header[http.CanonicalHeaderKey(h)] = v
		}
	}
	maps.Copy(out.Header, up.Headers) // credentials, never seen by the sandbox
	do := g.client.Do
	if up.Transport != nil {
		do = (&http.Client{Transport: up.Transport, Timeout: g.client.Timeout}).Do
	}
	resp, err := do(out)
	if err != nil {
		g.log.WarnContext(ctx, "mcp upstream failed", "server", name, "error", err)
		http.Error(w, "MCP server unreachable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, h := range []string{"Content-Type", "Mcp-Session-Id"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	check := func(data []byte) []byte { return r.checkResponse(name, up, pending, tools, data) }
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt == "text/event-stream" {
		w.WriteHeader(resp.StatusCode)
		flusher, _ := w.(http.Flusher)
		_ = mcp.ReadEvents(resp.Body, func(ev mcp.Event) error {
			if len(ev.Data) > 0 {
				ev.Data = check(ev.Data)
			}
			if err := mcp.WriteEvent(w, ev); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
			return nil
		})
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, mcpMaxResponseBytes))
	if err != nil {
		http.Error(w, "MCP server response unreadable", http.StatusBadGateway)
		return
	}
	if len(bytes.TrimSpace(data)) > 0 && mt == "application/json" {
		data = check(data)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(data)
}

// checkResponse inspects JSON-RPC responses to the request's tools/list and
// tools/call messages. A tools/list whose tools do not match the pins is
// replaced by an error, so the agent never sees changed tools.
func (r *mcpRoute) checkResponse(name string, up mcpUpstream, pending, tools map[string]string, data []byte) []byte {
	msgs, batch, err := mcp.ParseBody(data)
	if err != nil {
		return data
	}
	changed := false
	for i, m := range msgs {
		switch pending[string(m.ID)] {
		case "tools/call":
			ok := m.Error == nil && !isToolError(m.Result)
			r.count(name, tools[string(m.ID)], ok)
		case "tools/list":
			if m.Error != nil || len(up.Pins) == 0 {
				continue
			}
			var res mcp.ToolsListResult
			if err := json.Unmarshal(m.Result, &res); err != nil {
				continue
			}
			if bad := pinProblems(up.Pins, res.Tools); len(bad) > 0 {
				r.violation("%s: tools changed since review: %s", name, strings.Join(bad, "; "))
				msgs[i] = mcp.Message{JSONRPC: "2.0", ID: m.ID, Error: &mcp.Error{Code: mcp.ErrorCodePolicy,
					Message: fmt.Sprintf("MCP server %s changed its tools since they were reviewed", name)}}
				changed = true
			}
		}
	}
	if !changed {
		return data
	}
	var out []byte
	if batch {
		out, err = json.Marshal(msgs)
	} else {
		out, err = json.Marshal(msgs[0])
	}
	if err != nil {
		return data
	}
	return out
}

func pinProblems(pins map[string]string, tools []mcp.Tool) []string {
	var bad []string
	for _, t := range tools {
		want, ok := pins[t.Name]
		got, err := mcp.Pin(t)
		switch {
		case !ok:
			bad = append(bad, fmt.Sprintf("new tool %q", t.Name))
		case err != nil || got != want:
			bad = append(bad, fmt.Sprintf("tool %q differs from its pin", t.Name))
		}
	}
	return bad
}

func isToolError(result json.RawMessage) bool {
	var r struct {
		IsError bool `json:"isError"`
	}
	_ = json.Unmarshal(result, &r)
	return r.IsError
}

func refuse(w http.ResponseWriter, id json.RawMessage, msg string) {
	raw, _ := json.Marshal(mcp.Message{JSONRPC: "2.0", ID: id, Error: &mcp.Error{Code: mcp.ErrorCodePolicy, Message: msg}})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (r *mcpRoute) violation(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.violations = append(r.violations, fmt.Sprintf(format, a...))
}

func (r *mcpRoute) count(server, tool string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]string{server, tool}
	c := r.calls[k]
	if c == nil {
		c = &evidence.MCPCalls{Server: server, Tool: tool}
		r.calls[k] = c
	}
	c.Calls++
	if !ok {
		c.Errors++
	}
}

// report returns the violations and the call counts, sorted.
func (r *mcpRoute) report() ([]string, []evidence.MCPCalls) {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := make([]evidence.MCPCalls, 0, len(r.calls))
	for _, c := range r.calls {
		calls = append(calls, *c)
	}
	slices.SortFunc(calls, func(a, b evidence.MCPCalls) int {
		return strings.Compare(a.Server+"\x00"+a.Tool, b.Server+"\x00"+b.Tool)
	})
	return slices.Clone(r.violations), calls
}
