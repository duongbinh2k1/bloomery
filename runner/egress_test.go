package runner

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveEgress(t *testing.T) {
	out, dropped := resolveEgress(
		[]string{"gateway", "git", "registry", "pypi.org:443", " api.example.com "},
		map[string]string{"gateway": "litellm.internal:4000"},
		"https://gitlab.example.com/group/repo.git", "")
	require.Equal(t, []string{"litellm.internal:4000", "gitlab.example.com:443", "pypi.org:443", "api.example.com"}, out)
	require.Equal(t, []string{"registry"}, dropped, "a special name without an address fails closed")

	out, dropped = resolveEgress([]string{"git"}, map[string]string{"git": "git.internal:2222"}, "/srv/repo.git", "")
	require.Equal(t, []string{"git.internal:2222"}, out)
	require.Empty(t, dropped)
	_, dropped = resolveEgress([]string{"git"}, nil, "/srv/repo.git", "")
	require.Equal(t, []string{"git"}, dropped, "a local repository has no host")

	out, dropped = resolveEgress([]string{"gateway"}, nil, "", "http://litellm.svc:4000")
	require.Equal(t, []string{"litellm.svc:4000"}, out, "the leased gateway URL names the gateway")
	require.Empty(t, dropped)
}

func TestRepoHost(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/a/b.git":     "github.com:443",
		"http://gitea.local:3000/a/b":    "gitea.local:3000",
		"ssh://git@host.example/a/b.git": "host.example:22",
		"git@github.com:a/b.git":         "github.com:22",
		"file:///srv/repo.git":           "",
		"/srv/repo.git":                  "",
	} {
		require.Equal(t, want, repoHost(raw), raw)
	}
}
