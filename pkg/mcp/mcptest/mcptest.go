// Package mcptest is a small streamable HTTP MCP server for tests.
package mcptest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

// Server answers initialize, tools/list and tools/call.
type Server struct {
	URL string
	// SSE answers requests as event streams instead of JSON.
	SSE bool

	mu      sync.Mutex
	tools   []mcp.Tool
	calls   []string
	headers []http.Header
}

// New starts a server with tools; it stops when the test ends.
func New(t testing.TB, tools ...mcp.Tool) *Server {
	s := &Server{tools: tools}
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	s.URL = hs.URL + "/mcp"
	return s
}

// SetTools replaces the tools the server lists.
func (s *Server) SetTools(tools ...mcp.Tool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools = tools
}

// Calls are the tool names called so far.
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// Headers are the request headers seen so far.
func (s *Server) Headers() []http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]http.Header(nil), s.headers...)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var m mcp.Message
	if err := json.Unmarshal(body, &m); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.headers = append(s.headers, r.Header.Clone())
	tools := append([]mcp.Tool(nil), s.tools...)
	s.mu.Unlock()
	if len(m.ID) == 0 { // notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result any
	switch m.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "s1")
		result = map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "mcptest", "version": "1"}}
	case "tools/list":
		result = mcp.ToolsListResult{Tools: tools}
	case "tools/call":
		var p mcp.ToolCallParams
		_ = json.Unmarshal(m.Params, &p)
		s.mu.Lock()
		s.calls = append(s.calls, p.Name)
		s.mu.Unlock()
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok " + p.Name}}}
	default:
		result = map[string]any{}
	}
	raw, _ := json.Marshal(result)
	out, _ := json.Marshal(mcp.Message{JSONRPC: "2.0", ID: m.ID, Result: raw})
	if s.SSE {
		w.Header().Set("Content-Type", "text/event-stream")
		_ = mcp.WriteEvent(w, mcp.Event{Data: []byte(`{"jsonrpc":"2.0","method":"notifications/progress","params":{}}`)})
		_ = mcp.WriteEvent(w, mcp.Event{ID: "1", Data: out})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}
