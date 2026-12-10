package artifact

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateKey(t *testing.T) {
	for _, ok := range []string{"a", "runs/r1/docs/design.md", "a.b/c-d_e"} {
		require.NoError(t, ValidateKey(ok), ok)
	}
	for _, bad := range []string{"", "/a", "..", ".", "../a", "a/../b", "a/../../b", "a//b", "a/", "a\\b", "a\x00b"} {
		require.Error(t, ValidateKey(bad), "%q", bad)
	}
}
