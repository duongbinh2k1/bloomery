package runner

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitTokenAuth(t *testing.T) {
	g := newGit("a", "a@x", "glpat-x")
	require.Contains(t, g.env, "GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("oauth2:glpat-x")))
	require.NotContains(t, strings.Join(newGit("a", "a@x", "").env, " "), "Authorization", "no token, no header")
}
