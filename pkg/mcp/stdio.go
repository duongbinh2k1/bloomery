package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
)

// Limits of the stdio bridge.
const (
	stdioMaxMessage = 8 << 20
	stdioMaxRequest = 4 << 20
)

// ErrorCodeMethodNotFound is JSON-RPC's "method not found".
const ErrorCodeMethodNotFound = -32601

// StdioTransport is an http.RoundTripper that carries streamable HTTP MCP
// requests to a server speaking MCP's stdio transport (newline-delimited
// JSON-RPC on its stdin and stdout), so a stdio server can sit behind the
// same gateway, pins and audit as an http server (ADR 0076).
//
// Each POST's requests are written to stdin with fresh ids, and the
// response is the matching answers, with the caller's ids restored, as
// one JSON body. A POST with only notifications or responses gets 202.
// Requests the server sends to the client (sampling, roots, elicitation)
// are answered with "method not found"; its notifications are dropped.
// Other methods than POST get 405. Every request goes to the one process.
type StdioTransport struct {
	stdin io.Writer
	close func() error

	wmu sync.Mutex // one message per line

	mu      sync.Mutex
	next    int64
	pending map[string]chan Message
	err     error // set once stdout ends
	done    chan struct{}
}

// NewStdioTransport starts reading the server's stdout from rw; writes to
// rw reach its stdin. Close closes rw.
func NewStdioTransport(rw io.ReadWriteCloser) *StdioTransport {
	t := &StdioTransport{stdin: rw, close: rw.Close, pending: map[string]chan Message{}, done: make(chan struct{})}
	go t.read(rw)
	return t
}

// Close stops the transport and closes the server's stdio.
func (t *StdioTransport) Close() error { return t.close() }

// Done is closed when the server's stdout ends.
func (t *StdioTransport) Done() <-chan struct{} { return t.done }

func (t *StdioTransport) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	var err error
	for {
		var line []byte
		line, err = readLine(br)
		if err != nil {
			break
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		msgs, _, perr := ParseBody(line)
		if perr != nil {
			continue // a server's log line on stdout; not ours to answer
		}
		for _, m := range msgs {
			t.dispatch(m)
		}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("mcp: the stdio server exited")
	}
	t.mu.Lock()
	t.err = err
	t.mu.Unlock()
	close(t.done)
}

// readLine reads one line of at most stdioMaxMessage bytes.
func readLine(br *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(out)+len(chunk) > stdioMaxMessage {
			return nil, fmt.Errorf("mcp: stdio message larger than %d bytes", stdioMaxMessage)
		}
		out = append(out, chunk...)
		if !isPrefix {
			return out, nil
		}
	}
}

func (t *StdioTransport) dispatch(m Message) {
	isRequest := m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null"
	if isRequest {
		// Not on the reading goroutine: the server may be blocked writing
		// to stdout until someone reads it.
		go func() {
			_ = t.write(Message{JSONRPC: "2.0", ID: m.ID, Error: &Error{Code: ErrorCodeMethodNotFound,
				Message: "the Bloomery gateway does not serve " + m.Method}})
		}()
		return
	}
	if m.Method != "" || len(m.ID) == 0 {
		return // a notification
	}
	t.mu.Lock()
	ch, ok := t.pending[string(m.ID)]
	delete(t.pending, string(m.ID))
	t.mu.Unlock()
	if ok {
		ch <- m
	}
}

func (t *StdioTransport) write(m Message) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("mcp: encode: %w", err)
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if _, err := t.stdin.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("mcp: write to stdio server: %w", err)
	}
	return nil
}

// RoundTrip implements http.RoundTripper.
func (t *StdioTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer func() { _ = req.Body.Close() }()
	}
	if req.Method != http.MethodPost {
		return response(req, http.StatusMethodNotAllowed, nil), nil
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, stdioMaxRequest+1))
	if err != nil {
		return nil, fmt.Errorf("mcp: read request: %w", err)
	}
	if len(body) > stdioMaxRequest {
		return response(req, http.StatusRequestEntityTooLarge, nil), nil
	}
	msgs, batch, err := ParseBody(body)
	if err != nil {
		return response(req, http.StatusBadRequest, nil), nil
	}
	type call struct {
		id json.RawMessage
		ch chan Message
	}
	var calls []call
	for _, m := range msgs {
		if m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null" {
			t.mu.Lock()
			if t.err != nil {
				err := t.err
				t.mu.Unlock()
				return nil, err
			}
			t.next++
			own := json.RawMessage(strconv.FormatInt(t.next, 10))
			ch := make(chan Message, 1)
			t.pending[string(own)] = ch
			t.mu.Unlock()
			calls = append(calls, call{id: m.ID, ch: ch})
			m.ID = own
		}
		if err := t.write(m); err != nil {
			return nil, err
		}
	}
	if len(calls) == 0 {
		return response(req, http.StatusAccepted, nil), nil
	}
	out := make([]Message, 0, len(calls))
	for _, c := range calls {
		select {
		case m := <-c.ch:
			m.ID = c.id
			out = append(out, m)
		case <-t.done:
			t.mu.Lock()
			err := t.err
			t.mu.Unlock()
			return nil, err
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	var raw []byte
	if batch {
		raw, err = json.Marshal(out)
	} else {
		raw, err = json.Marshal(out[0])
	}
	if err != nil {
		return nil, fmt.Errorf("mcp: encode response: %w", err)
	}
	resp := response(req, http.StatusOK, raw)
	resp.Header.Set("Content-Type", "application/json")
	return resp, nil
}

func response(req *http.Request, status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Status: strconv.Itoa(status) + " " + http.StatusText(status),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Request: req,
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}

// ListToolsStdio lists the tools of a stdio server on rw (for
// `bloomery mcp pin --image`).
func ListToolsStdio(ctx context.Context, rw io.ReadWriteCloser) ([]Tool, error) {
	t := NewStdioTransport(rw)
	defer func() { _ = t.Close() }()
	c := &Client{URL: "http://stdio.invalid/", HTTP: &http.Client{Transport: t}}
	return c.ListTools(ctx)
}
