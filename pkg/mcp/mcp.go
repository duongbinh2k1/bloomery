// Package mcp holds the pieces of the Model Context Protocol that Bloomery
// checks (ADR 0025): tool pins, JSON-RPC messages over streamable HTTP
// (JSON or server-sent events), and a minimal client that lists tools.
package mcp

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gowebpki/jcs"
)

// Tool is an entry of a tools/list result.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// Pin is the hex sha256 of the JCS form of a tool's name, description and
// input schema: a change to any of them is a new tool as far as review goes.
func Pin(t Tool) (string, error) {
	schema := t.InputSchema
	if len(bytes.TrimSpace(schema)) == 0 {
		schema = json.RawMessage("null")
	}
	raw, err := json.Marshal(struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}{t.Name, t.Description, schema})
	if err != nil {
		return "", fmt.Errorf("mcp: encode tool %s: %w", t.Name, err)
	}
	canon, err := jcs.Transform(raw)
	if err != nil {
		return "", fmt.Errorf("mcp: canonicalize tool %s: %w", t.Name, err)
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// Message is a JSON-RPC 2.0 request, notification or response.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC error object.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ErrorCodePolicy is the JSON-RPC error code a gateway answers with when
// Bloomery's policy refuses a message (in the implementation-defined range).
const ErrorCodePolicy = -32001

// TaskErrorPinMismatch is the task error code when the runner's gateway
// refused an unpinned tool or saw a pinned tool change (ADR 0025). The
// server records it as its own audit event (mcp.pin_mismatch).
const TaskErrorPinMismatch = "mcp_pin_mismatch"

// ParseBody splits a JSON-RPC body into messages: a single object or a batch.
func ParseBody(body []byte) ([]Message, bool, error) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []Message
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, true, fmt.Errorf("mcp: decode batch: %w", err)
		}
		return batch, true, nil
	}
	var m Message
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, false, fmt.Errorf("mcp: decode message: %w", err)
	}
	return []Message{m}, false, nil
}

// ToolsListResult is the result of tools/list.
type ToolsListResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// ToolCallParams are the params of tools/call.
type ToolCallParams struct {
	Name string `json:"name"`
}

// Event is one server-sent event.
type Event struct {
	ID, Name string
	Data     []byte
}

// ReadEvents calls fn for each event of an SSE stream until EOF or an error
// from fn.
func ReadEvents(r io.Reader, fn func(Event) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	var ev Event
	var data [][]byte
	flush := func() error {
		if len(data) == 0 && ev.ID == "" && ev.Name == "" {
			return nil
		}
		ev.Data = bytes.Join(data, []byte("\n"))
		err := fn(ev)
		ev, data = Event{}, nil
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "data":
			data = append(data, []byte(value))
		case "id":
			ev.ID = value
		case "event":
			ev.Name = value
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("mcp: read event stream: %w", err)
	}
	return flush()
}

// WriteEvent writes ev in SSE form.
func WriteEvent(w io.Writer, ev Event) error {
	var b strings.Builder
	if ev.ID != "" {
		b.WriteString("id: " + ev.ID + "\n")
	}
	if ev.Name != "" {
		b.WriteString("event: " + ev.Name + "\n")
	}
	for _, line := range strings.Split(string(ev.Data), "\n") {
		b.WriteString("data: " + line + "\n")
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}
