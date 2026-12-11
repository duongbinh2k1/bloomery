//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authn/oidctest"
)

// authClient is a browser: a cookie jar and helpers for Connect JSON calls.
type authClient struct {
	t    *testing.T
	base string
	http *http.Client
}

func newAuthClient(t *testing.T, base string) *authClient {
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &authClient{t: t, base: base, http: &http.Client{Jar: jar}}
}

// call sends a Connect unary JSON request; headers override the defaults.
func (c *authClient) call(method string, body string, headers map[string]string) (int, map[string]any) {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), http.MethodPost, c.base+"/"+method, strings.NewReader(body))
	require.NoError(c.t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	require.NoError(c.t, err)
	defer func() { _ = resp.Body.Close() }()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (c *authClient) whoami(headers map[string]string) (int, map[string]any) {
	return c.call("bloomery.v1.AuthService/WhoAmI", "{}", headers)
}

// DESIGN §11.1 / M8: OIDC sign-in (code + PKCE + nonce) creates a session
// cookie; cookie calls are refused unless they look same-site; personal API
// tokens work as bearer tokens until revoked; sign-out ends the session.
func TestOIDCSessionsAndTokens(t *testing.T) {
	idp := oidctest.New("bloomery-ui")
	t.Cleanup(idp.Close)
	addr := freeAddr(t)
	base, usersFile := startServerWith(t, func(sc *serveConfig) {
		sc.Listen = addr
		sc.OIDC = &authn.OIDCConfig{Issuer: idp.URL, ClientID: "bloomery-ui", RedirectURL: "http://" + addr + "/auth/callback"}
		sc.TokenLogin = true
	})

	var cfg map[string]any
	resp, err := http.Get(base + "/auth/config") //nolint:noctx // test
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&cfg))
	_ = resp.Body.Close()
	require.Equal(t, map[string]any{"oidc": true, "tokenLogin": true}, cfg)

	browser := newAuthClient(t, base)
	status, _ := browser.whoami(nil)
	require.Equal(t, http.StatusUnauthorized, status, "no session yet")

	idp.SignInAs(map[string]any{"preferred_username": "Alice"})
	resp, err = browser.http.Get(base + "/auth/login?next=/runs") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, "/runs", resp.Request.URL.Path, "back where the user started")

	status, me := browser.whoami(nil)
	require.Equal(t, http.StatusOK, status, me)
	require.Equal(t, "alice", me["user"], "the username claim, lower-cased")
	require.Equal(t, authn.MethodSession, me["method"])
	require.Nil(t, me["orgAdmin"])

	// CSRF: a cookie alone is not enough from another site.
	status, _ = browser.whoami(map[string]string{"Origin": "https://evil.example"})
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = browser.whoami(map[string]string{"Content-Type": "text/plain"})
	require.Equal(t, http.StatusUnauthorized, status)

	// Personal API tokens.
	status, created := browser.call("bloomery.v1.AuthService/CreateAPIToken", `{"name":"ci","ttlDays":7}`, nil)
	require.Equal(t, http.StatusOK, status, created)
	tok := created["token"].(string)
	require.True(t, strings.HasPrefix(tok, authn.APITokenPrefix))
	cli := newAuthClient(t, base)
	status, me = cli.whoami(map[string]string{"Authorization": "Bearer " + tok})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "alice", me["user"])
	require.Equal(t, authn.MethodAPIToken, me["method"])
	status, _ = browser.call("bloomery.v1.AuthService/CreateAPIToken", `{"name":"","ttlDays":7}`, nil)
	require.Equal(t, http.StatusBadRequest, status)
	status, _ = browser.call("bloomery.v1.AuthService/CreateAPIToken", `{"name":"x","ttlDays":400}`, nil)
	require.Equal(t, http.StatusBadRequest, status)
	status, list := browser.call("bloomery.v1.AuthService/ListAPITokens", `{}`, nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, list["tokens"], 1)
	id := created["info"].(map[string]any)["id"].(string)
	admin := newAuthClient(t, base)
	adminTok, err := authn.TokenFor(usersFile, "admin")
	require.NoError(t, err)
	status, _ = admin.call("bloomery.v1.AuthService/RevokeAPIToken", `{"id":"`+id+`"}`, map[string]string{"Authorization": "Bearer " + adminTok})
	require.Equal(t, http.StatusNotFound, status, "only the owner revokes a token")
	status, _ = browser.call("bloomery.v1.AuthService/RevokeAPIToken", `{"id":"`+id+`"}`, nil)
	require.Equal(t, http.StatusOK, status)
	status, _ = cli.whoami(map[string]string{"Authorization": "Bearer " + tok})
	require.Equal(t, http.StatusUnauthorized, status, "revoked")

	// Sign out ends the session.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/auth/logout", nil)
	require.NoError(t, err)
	resp, err = browser.http.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	status, _ = browser.whoami(nil)
	require.Equal(t, http.StatusUnauthorized, status)

	// Token sign-in (dev): a users-file token starts a session.
	status, _ = browser.call("auth/token", `{"token":"`+adminTok+`"}`, nil)
	require.Equal(t, http.StatusOK, status)
	status, me = browser.whoami(nil)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "admin", me["user"])
	require.Equal(t, true, me["orgAdmin"])
	status, _ = newAuthClient(t, base).call("auth/token", `{"token":"bly_nope_nope_nope_nope_nope"}`, nil)
	require.Equal(t, http.StatusUnauthorized, status)

	// A callback without a sign-in in progress, and an unusable username.
	resp, err = newAuthClient(t, base).http.Get(base + "/auth/callback?code=x&state=y") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	idp.SignInAs(map[string]any{"preferred_username": "not a valid id!"})
	resp, err = newAuthClient(t, base).http.Get(base + "/auth/login") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// M8: the UI is served without credentials and with a strict CSP, while
// the API behind it still requires them.
func TestUIIsPublicAPIIsNot(t *testing.T) {
	base, _ := startServerWith(t, func(*serveConfig) {})
	get := func(path string) (int, http.Header) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header
	}
	for _, p := range []string{"/", "/runs/123", "/inbox"} {
		code, h := get(p)
		require.Equal(t, http.StatusOK, code, p)
		require.Contains(t, h.Get("Content-Type"), "text/html", p)
		require.Contains(t, h.Get("Content-Security-Policy"), "script-src 'self'", p)
	}
	status, _ := newAuthClient(t, base).call("bloomery.v1.RunService/ListRuns", "{}", nil)
	require.Equal(t, http.StatusUnauthorized, status)
	code, _ := get("/hooks/local/x")
	require.Equal(t, http.StatusMethodNotAllowed, code, "webhook paths are not the UI")
}
