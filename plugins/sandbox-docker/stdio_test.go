package sandboxdocker

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// A stdio helper is hardened, pinned, and never gets a mount or a value of
// its environment on the command line (ADR 0076).
func TestStdioCreateArgs(t *testing.T) {
	img := "ghcr.io/acme/mcp@sha256:" + strings.Repeat("a", 64)
	args, err := stdioCreateArgs("abc", sandbox.StdioService{Name: "gh", Image: img, Command: []string{"stdio", "--ro"},
		Env: map[string]string{"GITHUB_TOKEN": "secret-value"}})
	require.NoError(t, err)
	joined := strings.Join(args, " ")
	for _, want := range []string{"--interactive", "--read-only", "--cap-drop ALL", "--security-opt no-new-privileges",
		"--init", "--pids-limit 256", "--memory 512m", "--label dev.bloomery.sandbox=abc", "--name bloomery-mcp-abc-gh",
		img + " stdio --ro"} {
		require.Contains(t, joined, want)
	}
	for _, never := range []string{"--mount", "-v", "--volume", "--privileged", "secret-value", "--network-alias"} {
		require.NotContains(t, args, never)
		require.NotContains(t, joined, "secret-value")
	}

	_, err = stdioCreateArgs("abc", sandbox.StdioService{Name: "gh", Image: "ghcr.io/acme/mcp:latest"})
	require.ErrorContains(t, err, "pinned by digest")
	_, err = stdioCreateArgs("abc", sandbox.StdioService{Name: "Bad Name", Image: img})
	require.ErrorContains(t, err, "invalid helper name")
	_, err = stdioCreateArgs("abc", sandbox.StdioService{Name: ProxyAlias, Image: img})
	require.Error(t, err)
}

// Egress for a helper needs the egress proxy, as for a sandbox.
func TestStdioEgressNeedsNetworker(t *testing.T) {
	b := &box{id: "abc", bin: "/nonexistent/docker", p: &Provider{}}
	_, err := b.AttachStdio(t.Context(), sandbox.StdioService{Name: "gh", Image: "r.example/m@sha256:" + strings.Repeat("a", 64),
		Egress: sandbox.EgressPolicy{Allow: []string{"api.github.com:443"}}})
	require.ErrorContains(t, err, "no egress proxy")
}

// A stopped helper's stdout pipe is closed by exec: reading it is the end
// of the output (io.EOF), not an error (ADR 0076).
func TestStoppedHelperReadsEOF(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, r.Close())
	h := &helper{stdin: nopWriteCloser{}, stdout: r, stop: func() {}}
	_, err = io.ReadAll(h)
	require.NoError(t, err)
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }
