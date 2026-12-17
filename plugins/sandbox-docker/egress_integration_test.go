//go:build docker

package sandboxdocker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

const curlImage = "docker.io/curlimages/curl:8.11.1"

// linuxBloomery cross-compiles bloomery for the container's OS and the
// host's architecture (docker on linux, podman machine on macOS).
func linuxBloomery(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "bloomery-linux")
	cmd := exec.Command("go", "build", "-o", out, "../../cmd/bloomery")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	b, err := cmd.CombinedOutput()
	require.NoError(t, err, string(b))
	return out
}

// fakeGateway runs an HTTP server on the outbound network, standing in for
// the model gateway.
func fakeGateway(t *testing.T, bin, network string) string {
	t.Helper()
	name := "bloomery-test-gateway-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))
	_, _ = runCLI(context.Background(), bin, nil, "rm", "-f", name)
	_, err := runCLI(t.Context(), bin, nil, "run", "-d", "--name", name, "--network", network, DefaultImage,
		"sh", "-c", `while true; do printf 'HTTP/1.0 200 OK\r\nContent-Length: 11\r\n\r\ngateway-ok\n' | nc -l -p 8080 >/dev/null; done`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = runCLI(context.Background(), bin, nil, "rm", "-f", name) })
	// The container is up before nc listens; a call in between gets the
	// proxy's 502 for a refused dial.
	require.Eventually(t, func() bool {
		out, err := runCLI(t.Context(), bin, nil, "exec", name, "netstat", "-ltn")
		return err == nil && strings.Contains(out, ":8080 ")
	}, 30*time.Second, 200*time.Millisecond, "the fake gateway listens on 8080")
	return name
}

// TestEgressAllowlist is the M4 DoD: inside the docker sandbox, a host off
// the allowlist is blocked (through the proxy and directly) and the
// allowlisted gateway answers.
func TestEgressAllowlist(t *testing.T) {
	p := New(Config{EgressProxyBinary: linuxBloomery(t)})
	bin, err := p.Binary()
	require.NoError(t, err)
	require.NoError(t, p.net.(*proxyNet).outbound(t.Context(), bin))
	gw := fakeGateway(t, bin, p.cfg.EgressNetwork)

	sb, err := p.Create(t.Context(), sandbox.Spec{
		Template: sandbox.TemplateRef{Image: curlImage}, Workdir: "/workspace",
		Mounts:  []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
		Egress:  sandbox.EgressPolicy{Allow: []string{gw + ":8080"}},
		Timeout: 2 * time.Minute,
	})
	require.NoError(t, err)
	b := sb.(*box)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })

	out, code := run(t, sb, "curl -fsS --max-time 10 http://"+gw+":8080/health")
	if code != 0 {
		logs, _ := runCLI(context.Background(), bin, nil, "logs", "bloomery-egress-"+b.id)
		t.Fatalf("gateway call failed: %s\nproxy logs:\n%s", out, logs)
	}
	require.Equal(t, "gateway-ok\n", out, "the allowlisted gateway answers through the proxy")

	out, code = run(t, sb, "curl -sS --max-time 10 -o /dev/null -w '%{http_code}' https://example.com")
	require.NotEqual(t, 0, code, "https://example.com is blocked: %s", out)
	require.Contains(t, out, "403", "the proxy refuses the CONNECT")

	out, code = run(t, sb, "curl -sS --max-time 5 --noproxy '*' https://example.com")
	require.NotEqual(t, 0, code, "no direct route out of the sandbox network: %s", out)
	out, code = run(t, sb, "curl -sS --max-time 5 --noproxy '*' http://1.1.1.1/")
	require.NotEqual(t, 0, code, "no direct route to an IP either: %s", out)

	// Destroy removes the sidecar and the sandbox's network.
	require.NoError(t, sb.Destroy(t.Context()))
	_, err = runCLI(t.Context(), bin, nil, "inspect", "bloomery-egress-"+b.id)
	require.Error(t, err, "the proxy sidecar is gone")
	_, err = runCLI(t.Context(), bin, nil, "network", "inspect", "bloomery-sb-"+b.id)
	require.Error(t, err, "the internal network is gone")
}
