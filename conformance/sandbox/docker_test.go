//go:build docker

package sandbox

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// TestDockerProvider runs the suite against the docker provider (docker or
// podman on PATH): go test -tags docker ./conformance/sandbox
func TestDockerProvider(t *testing.T) {
	p, err := sandbox.Builtins.New("docker", nil)
	require.NoError(t, err)
	Run(t, p)
}
