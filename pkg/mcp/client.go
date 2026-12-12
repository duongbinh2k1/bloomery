package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
)

// ProtocolVersion is the MCP revision the client asks for.
const ProtocolVersion = "2025-06-18"

// Client speaks just enough streamable HTTP MCP to list a server's tools.
type Client struct {
	URL     string
	Headers http.Header
	HTTP    *http.Client
	session string
	nextID  int
}

// ListTools initializes a session and returns every tool, following cursors.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	if _, err := c.call(ctx, "initialize", map[string]any{"protocolVersion": ProtocolVersion,
		"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "bloomery", "version": "0"}}); err != nil {
		return nil, err
	}
	if err := c.notify(ctx, "notifications/initialized"); err != nil {
		return nil, err
	}
	var tools []Tool
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var res ToolsListResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp: decode tools/list: %w", err)
		}
		tools = append(tools, res.Tools...)
		if res.NextCursor == "" {
			return tools, nil
		}
		cursor = res.NextCursor
	}
}

// CallTool calls a tool on an initialized session (ListTools initializes
// one) and returns its result.
func (c *Client) CallTool(ctx context.Context, name string, arguments any) (ToolResult, error) {
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		return ToolResult{}, err
	}
	var res ToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ToolResult{}, fmt.Errorf("mcp: decode tools/call: %w", err)
	}
	return res, nil
}

func (c *Client) notify(ctx context.Context, method string) error {
	resp, err := c.post(ctx, Message{JSONRPC: "2.0", Method: method})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.nextID++
	p, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("mcp: encode %s: %w", method, err)
	}
	id := json.RawMessage(strconv.Itoa(c.nextID))
	resp, err := c.post(ctx, Message{JSONRPC: "2.0", ID: id, Method: method, Params: p})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		c.session = s
	}
	var found *Message
	match := func(body []byte) error {
		msgs, _, err := ParseBody(body)
		if err != nil {
			return err
		}
		for i := range msgs {
			if bytes.Equal(msgs[i].ID, id) {
				found = &msgs[i]
			}
		}
		return nil
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt == "text/event-stream" {
		err = ReadEvents(resp.Body, func(ev Event) error {
			if found != nil || len(ev.Data) == 0 {
				return nil
			}
			return match(ev.Data)
		})
	} else {
		var body []byte
		if body, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20)); err == nil {
			err = match(body)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("mcp: %s: %w", method, err)
	}
	if found == nil {
		return nil, fmt.Errorf("mcp: %s: no response", method)
	}
	if found.Error != nil {
		return nil, fmt.Errorf("mcp: %s: %d %s", method, found.Error.Code, found.Error.Message)
	}
	return found.Result, nil
}

func (c *Client) post(ctx context.Context, m Message) (*http.Response, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("mcp: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("mcp: request: %w", err)
	}
	for k, v := range c.Headers {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ProtocolVersion)
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp: %s: %w", m.Method, err)
	}
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("mcp: %s: HTTP %d: %s", m.Method, resp.StatusCode, bytes.TrimSpace(body))
	}
	return resp, nil
}
