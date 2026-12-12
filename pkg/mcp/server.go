package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// Content is one item of a tool result.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolResult is the result of tools/call.
type ToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// TextResult is a result with one text item.
func TextResult(text string, isError bool) ToolResult {
	return ToolResult{Content: []Content{{Type: "text", Text: text}}, IsError: isError}
}

// ToolServer is a minimal streamable HTTP MCP server that answers with
// JSON (no event streams, no sessions): initialize, ping, tools/list and
// tools/call. Bloomery serves its own tools with it.
type ToolServer struct {
	Name, Version string
	Tools         []Tool
	// Call runs a tool; arguments are the raw tools/call arguments.
	Call func(ctx context.Context, name string, arguments json.RawMessage) ToolResult
	// MaxRequestBytes bounds a request body (1 MiB when 0).
	MaxRequestBytes int64
}

func (s *ToolServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	limit := s.MaxRequestBytes
	if limit == 0 {
		limit = 1 << 20
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		http.Error(w, "request too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	msgs, batch, err := ParseBody(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var out []Message
	for _, m := range msgs {
		if len(m.ID) == 0 { // notification
			continue
		}
		out = append(out, s.answer(r.Context(), m))
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var raw []byte
	if batch {
		raw, err = json.Marshal(out)
	} else {
		raw, err = json.Marshal(out[0])
	}
	if err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

// JSON-RPC error codes.
const (
	errMethodNotFound = -32601
	errInvalidParams  = -32602
)

func (s *ToolServer) answer(ctx context.Context, m Message) Message {
	var result any
	switch m.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": s.Name, "version": s.Version}}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = ToolsListResult{Tools: s.Tools}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
			return Message{JSONRPC: "2.0", ID: m.ID, Error: &Error{Code: errInvalidParams, Message: "tools/call needs a tool name"}}
		}
		known := false
		for _, t := range s.Tools {
			known = known || t.Name == p.Name
		}
		if !known {
			return Message{JSONRPC: "2.0", ID: m.ID, Error: &Error{Code: errInvalidParams, Message: "unknown tool " + p.Name}}
		}
		result = s.Call(ctx, p.Name, p.Arguments)
	default:
		return Message{JSONRPC: "2.0", ID: m.ID, Error: &Error{Code: errMethodNotFound, Message: "method not found: " + m.Method}}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return Message{JSONRPC: "2.0", ID: m.ID, Error: &Error{Code: errInvalidParams, Message: err.Error()}}
	}
	return Message{JSONRPC: "2.0", ID: m.ID, Result: raw}
}
