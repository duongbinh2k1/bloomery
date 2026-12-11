package authn

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/runs/1":                "/runs/1",
		"":                       "/",
		"//evil.example/x":       "/",
		"/\\evil.example":        "/",
		"https://evil.example/x": "/",
		"runs":                   "/",
	} {
		require.Equal(t, want, safeNext(in), in)
	}
}

func TestSameOrigin(t *testing.T) {
	req := func(method, ct, origin string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), method, "http://bloomery.example/bloomery.v1.RunService/ListRuns", nil)
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	require.True(t, sameOrigin(req(http.MethodPost, "application/json", "")))
	require.True(t, sameOrigin(req(http.MethodPost, "application/connect+json", "http://bloomery.example")))
	require.True(t, sameOrigin(req(http.MethodPost, "application/proto", "")))
	require.False(t, sameOrigin(req(http.MethodPost, "application/json", "https://evil.example")), "another origin")
	require.False(t, sameOrigin(req(http.MethodPost, "text/plain", "")), "a simple request a form can send")
	require.False(t, sameOrigin(req(http.MethodPost, "application/x-www-form-urlencoded", "")))
	require.False(t, sameOrigin(req(http.MethodGet, "application/json", "")), "no cookie auth on GET")
}
