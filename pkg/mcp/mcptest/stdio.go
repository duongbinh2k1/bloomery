package mcptest

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/mcp"
)

// Stdio is s served over MCP's stdio transport: what the caller writes is
// the server's stdin, what it reads is its stdout. Before answering, the
// server prints a log line and sends the client a request of its own
// (roots/list), as real servers do. Close ends the server.
func (s *Server) Stdio() io.ReadWriteCloser {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &pipe{r: outR, w: inW, closers: []io.Closer{inW, outR}}
	var wmu sync.Mutex
	write := func(b []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = outW.Write(append(bytes.TrimSpace(b), '\n'))
	}
	go func() {
		defer func() { _ = outW.Close() }()
		write([]byte("mcptest: starting (a log line on stdout)"))
		write([]byte(`{"jsonrpc":"2.0","id":"srv-1","method":"roots/list"}`))
		sc := bufio.NewScanner(inR)
		sc.Buffer(make([]byte, 64<<10), 8<<20)
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			if bytes.Contains(line, []byte(`"id":"srv-1"`)) {
				s.mu.Lock()
				s.calls = append(s.calls, "answered roots/list")
				s.mu.Unlock()
				continue
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/mcp", bytes.NewReader(line))
			s.ServeHTTP(rec, req)
			if body := rec.Body.Bytes(); len(bytes.TrimSpace(body)) > 0 {
				write(body)
			}
		}
	}()
	return p
}

type pipe struct {
	r       io.Reader
	w       io.Writer
	closers []io.Closer
}

func (p *pipe) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipe) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipe) Close() error {
	for _, c := range p.closers {
		_ = c.Close()
	}
	return nil
}

// NewStdio is a server for Stdio only (no HTTP listener).
func NewStdio(tools ...mcp.Tool) *Server { return &Server{tools: tools} }
