//go:build integration

package scim

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) {
	if v := s[name]; v != "" {
		return v, nil
	}
	return "", plugin.ErrSecretNotSet
}

type fixture struct {
	t     *testing.T
	h     http.Handler
	creds *authn.Credentials
	auth  *authn.Auth
	conn  *pgx.Conn
}

func setup(t *testing.T) *fixture {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	_, err = NewHandler(ctx, New(st), Config{}, secrets{}, slog.Default())
	require.ErrorContains(t, err, "BLOOMERY_SCIM_TOKEN is not set")
	h, err := NewHandler(ctx, New(st), Config{TokenEnv: "IDP_SCIM"}, secrets{"IDP_SCIM": "s3cret"}, slog.Default())
	require.NoError(t, err)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	creds := authn.NewCredentials(st, 0)
	return &fixture{t: t, h: h, creds: creds, auth: &authn.Auth{Credentials: creds}, conn: conn}
}

func (f *fixture) raw(token, method, path, body string) (int, map[string]any) {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", contentType)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	var out map[string]any
	if w.Body.Len() > 0 {
		require.NoError(f.t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
		require.Equal(f.t, contentType, w.Header().Get("Content-Type"))
	}
	return w.Code, out
}

// do sends a request with the SCIM token and requires status.
func (f *fixture) do(status int, method, path, body string) map[string]any {
	f.t.Helper()
	code, out := f.raw("s3cret", method, path, body)
	require.Equal(f.t, status, code, "%s %s: %v", method, path, out)
	return out
}

func (f *fixture) groups(user string) []string {
	f.t.Helper()
	g, err := f.creds.Groups(f.t.Context(), user)
	require.NoError(f.t, err)
	return g
}

func (f *fixture) blocked(user string) bool {
	f.t.Helper()
	b, err := f.creds.Blocked(f.t.Context(), user)
	require.NoError(f.t, err)
	return b
}

// signedIn reports whether the bearer credential still authenticates.
func (f *fixture) signedIn(token string) bool {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	_, _, ok := f.auth.Authenticate(r)
	return ok
}

func (f *fixture) events(eventType string) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.conn.QueryRow(f.t.Context(), "SELECT count(*) FROM outbox WHERE event_type = $1", eventType).Scan(&n))
	return n
}

// ADR 0048: the identity provider's token is required, and only it.
func TestSCIMAuthentication(t *testing.T) {
	f := setup(t)
	tok, _, err := f.creds.CreateToken(t.Context(), "admin", "cli", time.Hour)
	require.NoError(t, err)
	for _, bearer := range []string{"", "wrong", tok} {
		code, out := f.raw(bearer, http.MethodGet, Prefix+"Users", "")
		require.Equal(t, http.StatusUnauthorized, code, bearer)
		require.Equal(t, []any{errorSchema}, out["schemas"])
	}
	out := f.do(http.StatusOK, http.MethodGet, Prefix+"ServiceProviderConfig", "")
	require.Equal(t, map[string]any{"supported": true}, out["patch"])
	f.do(http.StatusNotFound, http.MethodGet, Prefix+"Schemas", "")
	f.do(http.StatusRequestEntityTooLarge, http.MethodPost, Prefix+"Users", `{"userName":"`+strings.Repeat("a", maxBody)+`"}`)
}

// ADR 0048: users and memberships follow the provider; deactivating ends
// every credential and role at once, reactivating restores the groups.
func TestSCIMProvisioning(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	token, _, err := f.creds.CreateToken(ctx, "ana@x.io", "cli", time.Hour)
	require.NoError(t, err)
	session, _, err := f.creds.CreateSession(ctx, "ana@x.io", "oidc")
	require.NoError(t, err)
	_, err = f.creds.SyncGroups(ctx, "ana@x.io", authn.GroupSourceOIDC, []string{"from-oidc"}, time.Now().Add(time.Hour))
	require.NoError(t, err)

	ana := f.do(http.StatusCreated, http.MethodPost, Prefix+"Users",
		`{"schemas":["`+userSchema+`"],"userName":"Ana@X.io","externalId":"e-ana","name":{"givenName":"Ana"}}`)
	require.Equal(t, "ana@x.io", ana["userName"], "the Bloomery user id is lowercase, as OIDC sign-in makes it")
	require.Equal(t, true, ana["active"])
	anaID := ana["id"].(string)
	f.do(http.StatusConflict, http.MethodPost, Prefix+"Users", `{"userName":"ANA@x.io"}`)
	bo := f.do(http.StatusCreated, http.MethodPost, Prefix+"Users", `{"userName":"bo"}`)
	boID := bo["id"].(string)

	list := f.do(http.StatusOK, http.MethodGet, Prefix+`Users?filter=userName+eq+%22ANA@X.IO%22`, "")
	require.EqualValues(t, 1, list["totalResults"])
	require.Equal(t, anaID, list["Resources"].([]any)[0].(map[string]any)["id"])
	list = f.do(http.StatusOK, http.MethodGet, Prefix+`Users?filter=externalId+eq+%22nope%22`, "")
	require.EqualValues(t, 0, list["totalResults"])
	list = f.do(http.StatusOK, http.MethodGet, Prefix+"Users?startIndex=2&count=5", "")
	require.EqualValues(t, 2, list["totalResults"])
	require.EqualValues(t, 1, list["itemsPerPage"])
	f.do(http.StatusBadRequest, http.MethodGet, Prefix+`Users?filter=userName+co+%22a%22`, "")

	// Groups become memberships of source scim.
	f.do(http.StatusBadRequest, http.MethodPost, Prefix+"Groups", `{"displayName":"x","members":[{"value":"`+anaID[:8]+`"}]}`)
	f.do(http.StatusBadRequest, http.MethodPost, Prefix+"Groups", `{"displayName":"x","members":[{"value":"00000000-0000-0000-0000-000000000001"}]}`)
	devs := f.do(http.StatusCreated, http.MethodPost, Prefix+"Groups", `{"displayName":"core-devs","members":[{"value":"`+anaID+`"}]}`)
	devsID := devs["id"].(string)
	f.do(http.StatusConflict, http.MethodPost, Prefix+"Groups", `{"displayName":"core-devs"}`)
	require.Equal(t, []string{"core-devs", "from-oidc"}, f.groups("ana@x.io"))
	f.do(http.StatusOK, http.MethodPatch, Prefix+"Groups/"+devsID,
		`{"schemas":["`+patchSchema+`"],"Operations":[{"op":"Add","path":"members","value":[{"value":"`+boID+`"}]}]}`)
	require.Equal(t, []string{"core-devs"}, f.groups("bo"))
	f.do(http.StatusOK, http.MethodPatch, Prefix+"Groups/"+devsID,
		`{"Operations":[{"op":"Remove","path":"members[value eq \"`+boID+`\"]"}]}`)
	require.Empty(t, f.groups("bo"))
	lookup := f.do(http.StatusOK, http.MethodGet, Prefix+`Groups?filter=displayName+eq+%22core-devs%22&excludedAttributes=members`, "")
	require.NotContains(t, lookup["Resources"].([]any)[0], "members")
	got := f.do(http.StatusOK, http.MethodGet, Prefix+"Groups/"+devsID, "")
	require.Equal(t, []any{map[string]any{"value": anaID, "display": "ana@x.io"}}, got["members"])

	// Entra ID deactivates: tokens, sessions and every membership end.
	require.True(t, f.signedIn(token))
	out := f.do(http.StatusOK, http.MethodPatch, Prefix+"Users/"+anaID, `{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`)
	require.Equal(t, false, out["active"])
	require.False(t, f.signedIn(token), "api token revoked")
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: authn.SessionCookie, Value: session})
	_, _, ok := f.auth.Authenticate(r)
	require.False(t, ok, "session revoked")
	require.Empty(t, f.groups("ana@x.io"), "oidc groups too")
	require.True(t, f.blocked("ana@x.io"))
	require.True(t, f.blocked("ANA@x.io"))
	require.False(t, f.blocked("bo"))
	require.False(t, f.blocked("carol"), "a user SCIM does not manage")
	_, _, err = f.creds.CreateSession(ctx, "ana@x.io", "oidc")
	require.ErrorIs(t, err, authn.ErrBlocked)
	_, _, err = f.creds.CreateToken(ctx, "ana@x.io", "cli", time.Hour)
	require.ErrorIs(t, err, authn.ErrBlocked)
	require.Equal(t, 1, f.events(EventUserDeactivated))
	require.Equal(t, 1, f.events(authn.EventUserRevoked))
	f.do(http.StatusOK, http.MethodPatch, Prefix+"Users/"+anaID, `{"Operations":[{"op":"replace","value":{"active":false}}]}`)
	require.Equal(t, 1, f.events(authn.EventUserRevoked), "already inactive: nothing more to revoke")

	// An inactive user stays a member in SCIM and gets the groups back.
	got = f.do(http.StatusOK, http.MethodGet, Prefix+"Groups/"+devsID, "")
	require.Len(t, got["members"], 1)
	f.do(http.StatusOK, http.MethodPatch, Prefix+"Users/"+anaID, `{"Operations":[{"op":"replace","path":"active","value":true}]}`)
	require.False(t, f.blocked("ana@x.io"))
	require.Equal(t, []string{"core-devs"}, f.groups("ana@x.io"))

	// Renaming a group renames every member's grant; PUT replaces members.
	f.do(http.StatusOK, http.MethodPatch, Prefix+"Groups/"+devsID, `{"Operations":[{"op":"replace","value":{"id":"`+devsID+`","displayName":"platform"}}]}`)
	require.Equal(t, []string{"platform"}, f.groups("ana@x.io"))
	f.do(http.StatusOK, http.MethodPut, Prefix+"Groups/"+devsID, `{"displayName":"platform","members":[{"value":"`+boID+`"}]}`)
	require.Empty(t, f.groups("ana@x.io"))
	require.Equal(t, []string{"platform"}, f.groups("bo"))

	// Renaming a user ends what the old id held.
	boToken, _, err := f.creds.CreateToken(ctx, "bo", "cli", time.Hour)
	require.NoError(t, err)
	f.do(http.StatusOK, http.MethodPut, Prefix+"Users/"+boID, `{"userName":"bob","active":true}`)
	require.False(t, f.signedIn(boToken))
	require.Empty(t, f.groups("bo"))
	require.Equal(t, []string{"platform"}, f.groups("bob"))
	f.do(http.StatusConflict, http.MethodPatch, Prefix+"Users/"+boID, `{"Operations":[{"op":"replace","path":"userName","value":"ana@x.io"}]}`)

	// Deleting a group drops its grants.
	f.do(http.StatusNoContent, http.MethodDelete, Prefix+"Groups/"+devsID, "")
	require.Empty(t, f.groups("bob"))
	f.do(http.StatusNotFound, http.MethodGet, Prefix+"Groups/"+devsID, "")

	// Deleting a user leaves a tombstone that stays blocked; the same
	// userName may be provisioned again.
	f.do(http.StatusNoContent, http.MethodDelete, Prefix+"Users/"+anaID, "")
	f.do(http.StatusNotFound, http.MethodGet, Prefix+"Users/"+anaID, "")
	f.do(http.StatusNotFound, http.MethodDelete, Prefix+"Users/"+anaID, "")
	require.True(t, f.blocked("ana@x.io"))
	list = f.do(http.StatusOK, http.MethodGet, Prefix+"Users", "")
	require.EqualValues(t, 1, list["totalResults"])
	again := f.do(http.StatusCreated, http.MethodPost, Prefix+"Users", `{"userName":"ana@x.io"}`)
	require.NotEqual(t, anaID, again["id"])
	require.False(t, f.blocked("ana@x.io"))
	f.do(http.StatusNotFound, http.MethodGet, Prefix+"Users/not-a-uuid", "")
}
