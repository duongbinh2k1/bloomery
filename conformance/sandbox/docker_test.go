//go:build docker

package sandbox

import (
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
	Run(t, p)
}
