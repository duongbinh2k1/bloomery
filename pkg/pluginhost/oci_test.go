package pluginhost_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost/ocitest"
)

func writePub(t *testing.T, pub any) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "cosign.pub")
	require.NoError(t, os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
	return p
}

func TestFetchVerifiesCosignSignatures(t *testing.T) {
	ctx := t.Context()
	bin := filepath.Join(t.TempDir(), "sandbox-echo")
	out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))
	ref := "oci://" + ocitest.Registry(t) + "/plugins/sandbox-echo"
	platform := runtime.GOOS + "/" + runtime.GOARCH
	m := pluginhost.Manifest{Name: "sandbox-echo", Interface: "sandbox", Version: "0.1.0"}
	digest, err := pluginhost.Push(ctx, ref+":0.1.0", m, map[string]string{platform: bin, "plan9/386": bin})
	require.NoError(t, err)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	cache := t.TempDir()
	src := pluginhost.Source{Ref: ref, Digest: digest, Keys: []crypto.PublicKey{key.Public()}}

	_, err = pluginhost.Fetch(ctx, src, "sandbox", cache)
	require.ErrorContains(t, err, "no cosign signature", "unsigned artifacts are refused")

	require.NoError(t, ocitest.Sign(ctx, ref, digest, other))
	_, err = pluginhost.Fetch(ctx, src, "sandbox", cache)
	require.ErrorContains(t, err, "no signature from a trusted key")
	entries, _ := os.ReadDir(cache)
	require.Empty(t, entries, "nothing is written before the signature checks out")

	require.NoError(t, ocitest.Sign(ctx, ref, digest, key))
	f, err := pluginhost.Fetch(ctx, src, "sandbox", cache)
	require.NoError(t, err)
	require.Equal(t, m.Name, f.Manifest.Name)
	got, err := os.ReadFile(f.Path)
	require.NoError(t, err)
	want, err := os.ReadFile(bin)
	require.NoError(t, err)
	require.Equal(t, want, got, "the binary for this platform")

	_, err = pluginhost.Fetch(ctx, src, "harness", cache)
	require.ErrorContains(t, err, `implements "sandbox", not "harness"`)

	// A signature over another digest does not cover this one.
	m2 := m
	m2.Version = "0.2.0"
	d2, err := pluginhost.Push(ctx, ref, m2, map[string]string{platform: bin})
	require.NoError(t, err)
	_, err = pluginhost.Fetch(ctx, pluginhost.Source{Ref: ref, Digest: d2, Keys: src.Keys}, "sandbox", cache)
	require.Error(t, err)

	_, err = pluginhost.Fetch(ctx, pluginhost.Source{Ref: ref + ":latest", Digest: digest, Keys: src.Keys}, "sandbox", cache)
	require.ErrorContains(t, err, "must not carry a tag")

	// ed25519 keys work too.
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	require.NoError(t, ocitest.Sign(ctx, ref, d2, edKey))
	_, err = pluginhost.Fetch(ctx, pluginhost.Source{Ref: ref, Digest: d2, Keys: []crypto.PublicKey{edKey.Public()}}, "sandbox", cache)
	require.NoError(t, err)

	// Through the host: declared by digest and key, started like any plugin.
	h, err := pluginhost.New(map[string]pluginhost.External{
		"echo": {OCI: ref, Digest: digest, PublicKeys: []string{writePub(t, key.Public())}},
	}, pluginhost.Options{CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	p, err := pluginhost.Open(ctx, h, sandbox.Builtins, "echo", nil)
	require.NoError(t, err)
	require.Equal(t, "echo", p.Info().Name)
}
