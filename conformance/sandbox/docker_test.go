//go:build docker

package sandbox

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// TestDockerProvider runs the suite against the docker provider (docker or
// podman on PATH): go test -tags docker ./conformance/sandbox
func TestDockerProvider(t *testing.T) {
	p, err := sandbox.Builtins.New(t.Context(), "docker", nil, plugin.Host{})
	require.NoError(t, err)
	StdioImage = pinnedImage(t, TemplateImage)
	Run(t, p)
}

// pinnedImage pulls image and returns it pinned by its repository digest,
// as stdio helpers require (ADR 0076).
func pinnedImage(t *testing.T, image string) string {
	t.Helper()
	bin, err := exec.LookPath("docker")
	if err != nil {
		bin, err = exec.LookPath("podman")
	}
	require.NoError(t, err)
	out, err := exec.CommandContext(t.Context(), bin, "pull", "-q", image).CombinedOutput()
	require.NoError(t, err, string(out))
	out, err = exec.CommandContext(t.Context(), bin, "image", "inspect", "--format", "{{index .RepoDigests 0}}", image).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}
