package resource

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillSourceCheck(t *testing.T) {
	commit := strings.Repeat("ab", 20)
	git := func(url, commit, path string) SkillSource {
		return SkillSource{Git: &GitSource{URL: url, Commit: commit, Path: path}}
	}
	ok := []SkillSource{
		git("https://git.example.com/skills.git", commit, "skills/api"),
		git("https://git.example.com/skills.git", strings.Repeat("c", 64), ""),
		git("http://127.0.0.1:8080/skills.git", commit, ""),
		{OCI: "registry.example.com/skills/api:1.4.0"},
		{OCI: "registry.example.com:5000/skills/api@sha256:" + strings.Repeat("0", 64)},
		{OCI: "localhost:5000/a/b:v1@sha256:" + strings.Repeat("f", 64)},
	}
	for _, s := range ok {
		require.NoError(t, s.Check(), s.String())
	}
	bad := map[string]SkillSource{
		"neither":         {},
		"both":            {Git: &GitSource{URL: "https://g.example/x", Commit: commit}, OCI: "r.example/a:1"},
		"branch":          git("https://git.example.com/x", "main", ""),
		"short commit":    git("https://git.example.com/x", commit[:12], ""),
		"plain http":      git("http://git.example.com/x", commit, ""),
		"credentials":     git("https://user:pw@git.example.com/x", commit, ""),
		"ssh":             git("ssh://git.example.com/x", commit, ""),
		"file":            git("file:///srv/x", commit, ""),
		"escape":          git("https://git.example.com/x", commit, "../etc"),
		"absolute":        git("https://git.example.com/x", commit, "/etc"),
		"option":          git("https://git.example.com/x", commit, "-x"),
		"unclean":         git("https://git.example.com/x", commit, "a//b"),
		"scheme":          {OCI: "oci://registry.example.com/a:1"},
		"docker hub":      {OCI: "library/alpine:3"},
		"uppercase":       {OCI: "registry.example.com/A:1"},
		"short digest":    {OCI: "registry.example.com/a@sha256:abc"},
		"no repository":   {OCI: "registry.example.com"},
		"treeish in path": git("https://git.example.com/x", commit, "a:b"),
	}
	for name, s := range bad {
		require.Error(t, s.Check(), name)
	}
}

func TestSkillSourceStringAndHost(t *testing.T) {
	g := SkillSource{Git: &GitSource{URL: "https://Git.Example.com:8443/skills.git", Commit: "c0ffee", Path: "a/b"}}
	require.Equal(t, "git+https://Git.Example.com:8443/skills.git@c0ffee//a/b", g.String())
	require.Equal(t, "git.example.com:8443", g.Host())
	o := SkillSource{OCI: "registry.example.com/skills/a:1"}
	require.Equal(t, "oci://registry.example.com/skills/a:1", o.String())
	require.Equal(t, "registry.example.com", o.Host())
	require.Empty(t, SkillSource{}.String())
}
