package authn

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
)

const tokA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestParseValidates(t *testing.T) {
	for name, doc := range map[string]string{
		"empty":     "users: []",
		"bad id":    "users: [{id: 'A B', token: " + tokA + "}]",
		"anonymous": "users: [{id: anonymous, token: " + tokA + "}]",
		"short":     "users: [{id: a, token: short}]",
		"dup id":    "users: [{id: a, token: " + tokA + "}, {id: a, token: " + tokA + "b}]",
		"dup token": "users: [{id: a, token: " + tokA + "}, {id: b, token: " + tokA + "}]",
		"role":      "users: [{id: a, token: " + tokA + ", roles: [viewer]}]",
		"yaml":      "users: [",
	} {
		_, err := Parse([]byte(doc))
		require.Error(t, err, name)
	}
	u, err := Parse([]byte("users: [{id: a, token: " + tokA + ", roles: [org-admin]}, {id: b, token: " + tokA + "b}]"))
	require.NoError(t, err)
	got, ok := u.Authenticate(tokA)
	require.True(t, ok)
	require.Equal(t, "a", got.ID)
	_, ok = u.Authenticate(tokA + "c")
	require.False(t, ok)
	require.Equal(t, []string{"a"}, u.OrgAdmins())
}

func TestMiddleware(t *testing.T) {
	u, err := Parse([]byte("users: [{id: alice, token: " + tokA + "}]"))
	require.NoError(t, err)
	var seen string
	h := Middleware(&Auth{Users: u}, []string{"/health/"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = SubjectFrom(r.Context()).ID
	}))
	do := func(path, auth string) int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		seen = ""
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusUnauthorized, do("/x", ""))
	require.Equal(t, http.StatusUnauthorized, do("/x", "Bearer nope"))
	require.Equal(t, http.StatusUnauthorized, do("/x", "Basic "+tokA))
	require.Equal(t, http.StatusOK, do("/x", "Bearer "+tokA))
	require.Equal(t, "alice", seen)
	require.Equal(t, http.StatusOK, do("/health/check", ""))
	require.Equal(t, authz.Anonymous.ID, seen)

	open := Middleware(nil, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = SubjectFrom(r.Context()).ID }))
	open.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x", nil))
	require.Equal(t, "anonymous", seen)
}

func TestEnsureDevUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "users.yaml")
	u, created, err := EnsureDevUsers(path, DevUserIDs)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, []string{"admin"}, u.OrgAdmins())
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	tok, err := TokenFor(path, "bob")
	require.NoError(t, err)
	got, ok := u.Authenticate(tok)
	require.True(t, ok)
	require.Equal(t, "bob", got.ID)

	again, created, err := EnsureDevUsers(path, DevUserIDs)
	require.NoError(t, err)
	require.False(t, created, "existing tokens are kept")
	_, ok = again.Authenticate(tok)
	require.True(t, ok)
	_, err = TokenFor(path, "zed")
	require.Error(t, err)
	_, err = TokenFor(filepath.Join(t.TempDir(), "none"), "bob")
	require.Error(t, err)
}
