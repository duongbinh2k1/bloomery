// Package egress is the sandbox egress proxy (DESIGN §13.3): an HTTP proxy
// that forwards CONNECT tunnels and plain-HTTP requests only to hosts on a
// host:port allowlist. Sandboxes reach nothing else: their network has no
// route out except through this proxy.
package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HealthPath answers 200 on direct (non-proxy) requests, for readiness.
const HealthPath = "/healthz"

// Rule is one allowlist entry: host (or *.suffix) and port.
type Rule struct {
	Host string // lowercase; "*.example.com" matches subdomains only
	Port int
}

// DefaultPort is used for entries without a port.
const DefaultPort = 443

// ParseAllow parses "host", "host:port", "*.domain:port" and "[v6]:port".
func ParseAllow(entries []string) ([]Rule, error) {
	out := make([]Rule, 0, len(entries))
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		host, port := e, DefaultPort
		if h, p, err := net.SplitHostPort(e); err == nil {
			n, perr := strconv.Atoi(p)
			if perr != nil || n < 1 || n > 65535 {
				return nil, fmt.Errorf("egress: %q: invalid port", e)
			}
			host, port = h, n
		} else if strings.Count(e, ":") == 1 {
			return nil, fmt.Errorf("egress: %q: %w", e, err)
		}
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if host == "" || host == "*" || strings.ContainsAny(host, "/ ") || (strings.Contains(host, "*") && !strings.HasPrefix(host, "*.")) ||
			strings.Count(host, "*") > 1 {
			return nil, fmt.Errorf("egress: %q: invalid host", e)
		}
		out = append(out, Rule{Host: host, Port: port})
	}
	return out, nil
}

// Allows reports whether host:port matches a rule.
func Allows(rules []Rule, host string, port int) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, r := range rules {
		if r.Port != port {
			continue
		}
		if suffix, ok := strings.CutPrefix(r.Host, "*"); ok {
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
			continue
		}
		if r.Host == host {
			return true
		}
	}
	return false
}

// Proxy is the egress proxy handler.
type Proxy struct {
	rules  []Rule
	log    *slog.Logger
	dialer *net.Dialer
	fwd    *httputil.ReverseProxy
	// IdleTimeout closes tunnels with no traffic for this long.
	IdleTimeout time.Duration
}

// New returns a proxy for the allowlist.
func New(rules []Rule, log *slog.Logger) *Proxy {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	p := &Proxy{rules: rules, log: log, dialer: d, IdleTimeout: 10 * time.Minute}
	p.fwd = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL = r.In.URL
			r.Out.Host = r.In.Host
			r.Out.Header.Del("Proxy-Authorization")
			r.Out.Header.Del("Proxy-Connection")
		},
		// Never use the proxy's own environment: it has no upstream proxy.
		Transport: &http.Transport{Proxy: nil, DialContext: p.dial, ForceAttemptHTTP2: false,
			ResponseHeaderTimeout: 5 * time.Minute, IdleConnTimeout: 90 * time.Second},
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	return p
}

// dial connects to an allowed address only; it is the last line of defence
// for the forwarding transport (redirects, keep-alive reuse).
func (p *Proxy) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := splitPort(addr, 80)
	if err != nil {
		return nil, err
	}
	if !Allows(p.rules, host, port) {
		return nil, fmt.Errorf("egress: %s is not allowed", addr)
	}
	return p.dialer.DialContext(ctx, network, net.JoinHostPort(host, strconv.Itoa(port)))
}

func splitPort(hostport string, def int) (string, int, error) {
	host, ps, err := net.SplitHostPort(hostport)
	if err != nil {
		if strings.Contains(err.Error(), "missing port") {
			return strings.Trim(hostport, "[]"), def, nil
		}
		return "", 0, fmt.Errorf("egress: %q: %w", hostport, err)
	}
	n, err := strconv.Atoi(ps)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, fmt.Errorf("egress: %q: invalid port", hostport)
	}
	return host, n, nil
}

// ServeHTTP implements http.Handler.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.connect(w, r)
		return
	}
	if !r.URL.IsAbs() {
		if r.URL.Path == HealthPath {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		http.Error(w, "egress proxy: absolute URL required", http.StatusBadRequest)
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "egress proxy: only http:// is forwarded; use CONNECT for https", http.StatusBadRequest)
		return
	}
	host, port, err := splitPort(r.URL.Host, 80)
	if err != nil || !Allows(p.rules, host, port) {
		p.deny(w, r.URL.Host)
		return
	}
	p.log.InfoContext(r.Context(), "egress allowed", "dest", net.JoinHostPort(host, strconv.Itoa(port)), "method", r.Method)
	p.fwd.ServeHTTP(w, r)
}

func (p *Proxy) deny(w http.ResponseWriter, dest string) {
	p.log.Warn("egress denied", "dest", dest)
	http.Error(w, "egress proxy: "+dest+" is not on the sandbox's egress allowlist", http.StatusForbidden)
}

// connect opens a tunnel to an allowed host:port.
func (p *Proxy) connect(w http.ResponseWriter, r *http.Request) {
	host, port, err := splitPort(r.Host, DefaultPort)
	if err != nil || !Allows(p.rules, host, port) {
		p.deny(w, r.Host)
		return
	}
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	up, err := p.dialer.DialContext(r.Context(), "tcp", dest)
	if err != nil {
		p.log.Warn("egress dial failed", "dest", dest, "error", err)
		http.Error(w, "egress proxy: cannot reach "+dest, http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		http.Error(w, "egress proxy: hijacking not supported", http.StatusInternalServerError)
		return
	}
	down, buf, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	p.log.Info("egress allowed", "dest", dest, "method", "CONNECT")
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		_ = up.Close()
		_ = down.Close()
		return
	}
	// Bytes the client sent after the CONNECT header (e.g. a TLS hello).
	if r := buf.Reader; r.Buffered() > 0 {
		head, _ := r.Peek(r.Buffered())
		if _, err := up.Write(head); err != nil {
			_ = up.Close()
			_ = down.Close()
			return
		}
	}
	p.splice(up, down)
}

// splice copies both ways until either side closes or goes idle.
func (p *Proxy) splice(a, b net.Conn) {
	var once sync.Once
	closeBoth := func() { once.Do(func() { _ = a.Close(); _ = b.Close() }) }
	defer closeBoth()
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32<<10)
		for {
			if p.IdleTimeout > 0 {
				_ = src.SetReadDeadline(time.Now().Add(p.IdleTimeout))
			}
			n, err := src.Read(buf)
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				// Half-close on EOF so the other direction can finish.
				if tc, ok := dst.(*net.TCPConn); ok && errors.Is(err, io.EOF) {
					_ = tc.CloseWrite()
				}
				return
			}
		}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	<-done
}

// ListenAndServe serves the proxy on addr until ctx ends.
func ListenAndServe(ctx context.Context, addr string, p *Proxy) error {
	srv := &http.Server{Addr: addr, Handler: p, ReadHeaderTimeout: 30 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return fmt.Errorf("egress: %w", err)
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return nil
	}
}
