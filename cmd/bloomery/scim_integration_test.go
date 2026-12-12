//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authn/oidctest"
	"github.com/duongbinh2k1/bloomery/internal/scim"
)

// ADR 0048: through the running server, a SCIM group grants roles to an
// OIDC user, and deactivating the user ends their token, their sign-in and
// their roles at once.
func TestSCIMDeactivationEndsAccess(t *testing.T) {
	t.Setenv(scim.DefaultTokenEnv, "idp-provisioning-token")
	idp := oidctest.New("bloomery-ui")
	t.Cleanup(idp.Close)
	addr := freeAddr(t)
	base, _ := startServerWith(t, func(sc *serveConfig) {
		sc.Listen = addr
		sc.OIDC = &authn.OIDCConfig{Issuer: idp.URL, ClientID: "bloomery-ui", RedirectURL: "http://" + addr + "/auth/callback"}
		sc.SCIM = &scim.Config{}
	})
	t.Setenv("BLOOMERY_SERVER", base)
	fixtures := filepath.Join(t.TempDir(), "org.yaml")
	require.NoError(t, os.WriteFile(fixtures, []byte("apiVersion: bloomery.dev/v1alpha1\nkind: Organization\n"+
		"metadata: {name: acme}\nspec: {admins: [admin, 'group:platform']}\n"), 0o600))
	mustCLI(t, "apply", "-f", fixtures)

	provision := func(method, path, body string) map[string]any {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+scim.Prefix+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer idp-provisioning-token")
		req.Header.Set("Content-Type", "application/scim+json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Less(t, resp.StatusCode, 300, string(raw))
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	user := provision(http.MethodPost, "Users", `{"userName":"Ana","externalId":"00u1"}`)
	provision(http.MethodPost, "Groups", `{"displayName":"platform","members":[{"value":"`+user["id"].(string)+`"}]}`)

	idp.SignInAs(map[string]any{"preferred_username": "ana"})
	ana := newAuthClient(t, base)
	resp, err := ana.http.Get(base + "/auth/login") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_, me := ana.whoami(nil)
	require.Equal(t, true, me["orgAdmin"], "an org-admin through the SCIM group")
	status, created := ana.call("bloomery.v1.AuthService/CreateAPIToken", `{"name":"ci","ttlDays":7}`, nil)
	require.Equal(t, http.StatusOK, status, created)
	bearer := map[string]string{"Authorization": "Bearer " + created["token"].(string)}

	provision(http.MethodPatch, "Users/"+user["id"].(string), `{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`)
	status, _ = newAuthClient(t, base).whoami(bearer)
	require.Equal(t, http.StatusUnauthorized, status, "the API token is revoked")
	status, _ = ana.whoami(nil)
	require.Equal(t, http.StatusUnauthorized, status, "the session is revoked")
	resp, err = newAuthClient(t, base).http.Get(base + "/auth/login") //nolint:noctx // test
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode, "signing in again is refused")

	// The UI does not swallow SCIM paths; other credentials are refused there.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+scim.Prefix+"Users", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+created["token"].(string))
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	require.Equal(t, "application/scim+json", resp.Header.Get("Content-Type"))
}
