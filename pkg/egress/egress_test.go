package egress

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseAllow(t *testing.T) {
	rules, err := ParseAllow([]string{"api.example.com", "gw.local:4000", "*.pypi.org:443", "[::1]:8080", " ", "Example.COM.:80"})
	require.NoError(t, err)
	require.Equal(t, []Rule{{"api.example.com", 443}, {"gw.local", 4000}, {"*.pypi.org", 443}, {"::1", 8080}, {"example.com", 80}}, rules)
	for _, bad := range []string{"host:0", "host:x", "*", "a*.b.com", "*.*.com", "a/b", "host:99999"} {
		_, err := ParseAllow([]string{bad})
		require.Error(t, err, bad)
	}
}

func TestAllows(t *testing.T) {
	rules, err := ParseAllow([]string{"api.example.com:443", "*.pypi.org:443", "gw:4000"})
	require.NoError(t, err)
	cases := []struct {
		host string
		port int
		want bool
	}{
		{"api.example.com", 443, true},
		{"API.example.com.", 443, true},
		{"api.example.com", 80, false},
		{"example.com", 443, false},
		{"files.pypi.org", 443, true},
		{"pypi.org", 443, false},
		{"evilpypi.org", 443, false},
		{"gw", 4000, true},
		{"gw", 4001, false},
	}
	for _, c := range cases {
		require.Equal(t, c.want, Allows(rules, c.host, c.port), "%s:%d", c.host, c.port)
	}
}

func proxyFor(t *testing.T, allow ...string) *url.URL {
	t.Helper()
	rules, err := ParseAllow(allow)
	require.NoError(t, err)
	srv := httptest.NewServer(New(rules, nil))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return u
}

// get issues a GET with the test's context.
func get(t *testing.T, c *http.Client, u string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	require.NoError(t, err)
	return c.Do(req)
}

func client(proxy *url.URL) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(proxy),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test server certificate
	}}
}

func TestForwardsAllowedHTTPAndDeniesOthers(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Proxy-Authorization"))
		_, _ = fmt.Fprintf(w, "hello %s", r.URL.Path)
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	_, port, _ := net.SplitHostPort(u.Host)
	p := proxyFor(t, "127.0.0.1:"+port)

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, up.URL+"/v1/models", nil)
	req.Header.Set("Proxy-Authorization", "Basic x")
	resp, err := client(p).Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, "hello /v1/models", string(body))

	resp, err = get(t, client(p), "http://localhost:"+port+"/") // same server, name not listed
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestConnectTunnel(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "secure")
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	_, port, _ := net.SplitHostPort(u.Host)

	resp, err := get(t, client(proxyFor(t, "127.0.0.1:"+port)), up.URL)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, "secure", string(body))

	resp, err = get(t, client(proxyFor(t, "127.0.0.1:1")), up.URL)
	if err == nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err, "CONNECT to an unlisted port is refused")
}

func TestRawConnectDenied(t *testing.T) {
	p := proxyFor(t, "allowed.invalid:443")
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", p.Host)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestHealthAndBadRequests(t *testing.T) {
	p := proxyFor(t)
	resp, err := get(t, http.DefaultClient, "http://"+p.Host+HealthPath)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp, err = get(t, http.DefaultClient, "http://"+p.Host+"/other")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	_, port, _ := net.SplitHostPort(p.Host)
	require.NotEmpty(t, strconv.Quote(port))
}
