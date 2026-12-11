package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/pluginhost/ocitest"
)

func TestPluginPushAndVerify(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sandbox-echo")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))
	manifest := filepath.Join(dir, "plugin.yaml")
	require.NoError(t, os.WriteFile(manifest, []byte("name: sandbox-echo\ninterface: sandbox\nversion: 0.1.0\n"), 0o600))
	ref := "oci://" + ocitest.Registry(t) + "/plugins/sandbox-echo"

	run := func(args ...string) (string, error) {
		cmd := newRootCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(t.Context())
		return buf.String(), err
	}
	digest, err := run("plugin", "push", ref+":0.1.0", "--manifest", manifest, "--binary", runtime.GOOS+"/"+runtime.GOARCH+"="+bin)
	require.NoError(t, err, digest)
	digest = strings.TrimSpace(digest)
	require.True(t, strings.HasPrefix(digest, "sha256:"))

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	require.NoError(t, err)
	pub := filepath.Join(dir, "cosign.pub")
	require.NoError(t, os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))

	verify := []string{"plugin", "verify", ref, "--digest", digest, "--key", pub, "--interface", "sandbox", "--cache-dir", filepath.Join(dir, "cache")}
	_, err = run(verify...)
	require.ErrorContains(t, err, "no cosign signature")
	require.NoError(t, ocitest.Sign(t.Context(), ref, digest, key))
	out2, err := run(verify...)
	require.NoError(t, err, out2)
	require.Contains(t, out2, "sandbox-echo 0.1.0 (sandbox) signature verified")
}
