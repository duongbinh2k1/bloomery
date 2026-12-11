//go:build integration

package server_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost/ocitest"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func apply(t *testing.T, svc *resource.Service, doc string) {
	t.Helper()
	var m map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(doc), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = svc.Apply(t.Context(), "root", obj, false)
	require.NoError(t, err)
}

// M9: a PluginInstall resource pins a signed OCI artifact; the server
// loads it only with a trusted key and verifies it before running it.
func TestPluginInstallResources(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	rbac := &authz.RBAC{OrgAdmins: []string{"root"}}
	svc := resource.NewService(st, resource.Options{Authorizer: rbac})
	rbac.Source = svc

	bin := filepath.Join(t.TempDir(), "sandbox-echo")
	out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))
	ref := "oci://" + ocitest.Registry(t) + "/plugins/sandbox-echo"
	digest, err := pluginhost.Push(ctx, ref, pluginhost.Manifest{Name: "sandbox-echo", Interface: "sandbox", Version: "0.1.0"},
		map[string]string{runtime.GOOS + "/" + runtime.GOARCH: bin})
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	require.NoError(t, ocitest.Sign(ctx, ref, digest, key))
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	require.NoError(t, err)
	pub := filepath.Join(t.TempDir(), "cosign.pub")
	require.NoError(t, os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))

	apply(t, svc, "kind: Organization\nmetadata: {name: acme}\nspec: {admins: [root]}")
	apply(t, svc, "kind: PluginInstall\nmetadata: {name: echo, scope: org}\nspec: {ref: \""+ref+"\", digest: \""+digest+"\"}")

	none, err := server.PluginInstalls(ctx, svc, nil, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.Empty(t, none, "without trusted keys nothing is loaded")

	ext, err := server.PluginInstalls(ctx, svc, []string{pub}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	require.Contains(t, ext, "echo")
	h, err := pluginhost.New(ext, pluginhost.Options{CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	p, err := pluginhost.Open(ctx, h, sandbox.Builtins, "echo", nil)
	require.NoError(t, err)
	require.Equal(t, "echo", p.Info().Name)

	// A key the artifact was not signed with refuses it.
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err = x509.MarshalPKIXPublicKey(other.Public())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
	ext, err = server.PluginInstalls(ctx, svc, []string{pub}, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	h2, err := pluginhost.New(ext, pluginhost.Options{CacheDir: t.TempDir()})
	require.NoError(t, err)
	_, err = pluginhost.Open(ctx, h2, sandbox.Builtins, "echo", nil)
	require.ErrorContains(t, err, "no signature from a trusted key")
}
