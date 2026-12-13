package skills

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/skills/skillstest"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

const skillMD = "---\nname: api-standard\ndescription: How APIs are designed.\n---\nUse JSON.\n"

// secrets is a fixed secret store that records what was asked.
type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) {
	v, ok := s[name]
	if !ok {
		return "", errors.New("secret not set")
	}
	return v, nil
}

func hostOf(u string) string {
	return strings.Split(strings.TrimPrefix(u, "http://"), "/")[0]
}

func fetcher(t *testing.T, host string, cred *Credential, sec secrets) *Fetcher {
	t.Helper()
	cfg := SourcesConfig{AllowedHosts: []string{host}}
	if cred != nil {
		cfg.Credentials = map[string]Credential{host: *cred}
	}
	f, err := NewFetcher(cfg, sec)
	require.NoError(t, err)
	return f
}

// The bundle from a git commit equals the bundle pushed from the same
// directory, and the commit pins it: a later commit on the branch changes
// nothing a fetch of the first commit returns.
func TestFetchGit(t *testing.T) {
	auth := skillstest.Auth{User: "bot", Password: "s3cret-token"}
	repo := skillstest.GitServer(t, auth)
	first := repo.Commit(map[string]string{"skills/api-standard/SKILL.md": skillMD, "skills/api-standard/lint.sh@x": "echo ok\n", "README.md": "other\n"})
	repo.Commit(map[string]string{"skills/api-standard/SKILL.md": skillMD + "Changed.\n"})

	want, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte(skillMD)}, {Path: "lint.sh", Mode: 0o755, Data: []byte("echo ok\n")}})
	require.NoError(t, err)

	f := fetcher(t, hostOf(repo.URL), &Credential{UsernameEnv: "U", PasswordEnv: "P"}, secrets{"U": "bot", "P": "s3cret-token"})
	src := api.SkillSource{Git: &api.GitSource{URL: repo.URL, Commit: first, Path: "skills/api-standard"}}
	got, err := f.Fetch(t.Context(), src)
	require.NoError(t, err)
	require.Equal(t, want.Digest, got.Bundle.Digest, "the same files give the same digest, wherever they come from")
	require.Equal(t, first, got.Resolved)

	t.Run("wrong credentials name the host, not the secret", func(t *testing.T) {
		f := fetcher(t, hostOf(repo.URL), &Credential{PasswordEnv: "P"}, secrets{"P": "wrong-value"})
		_, err := f.Fetch(t.Context(), src)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "wrong-value")
	})
	t.Run("no credentials", func(t *testing.T) {
		_, err := fetcher(t, hostOf(repo.URL), nil, nil).Fetch(t.Context(), src)
		require.Error(t, err)
	})
	t.Run("missing secret", func(t *testing.T) {
		f := fetcher(t, hostOf(repo.URL), &Credential{PasswordEnv: "NOPE"}, secrets{})
		_, err := f.Fetch(t.Context(), src)
		require.ErrorContains(t, err, "secret NOPE")
	})
	t.Run("host not allowed", func(t *testing.T) {
		f := fetcher(t, "git.example.com", nil, nil)
		_, err := f.Fetch(t.Context(), src)
		require.ErrorContains(t, err, "not in this server's skills.sources.allowedHosts")
	})
	t.Run("unknown commit", func(t *testing.T) {
		bad := src
		bad.Git = &api.GitSource{URL: repo.URL, Commit: strings.Repeat("a", 40), Path: "skills/api-standard"}
		_, err := f.Fetch(t.Context(), bad)
		require.ErrorContains(t, err, "is not in")
	})
	t.Run("branch names are refused", func(t *testing.T) {
		bad := api.SkillSource{Git: &api.GitSource{URL: repo.URL, Commit: "main"}}
		_, err := f.Fetch(t.Context(), bad)
		require.ErrorContains(t, err, "full commit id")
	})
	t.Run("missing path", func(t *testing.T) {
		bad := api.SkillSource{Git: &api.GitSource{URL: repo.URL, Commit: first, Path: "skills/nope"}}
		_, err := f.Fetch(t.Context(), bad)
		require.ErrorContains(t, err, `path "skills/nope"`)
	})
}

// Links in a skill directory are refused, as for a push.
func TestFetchGitRefusesLinks(t *testing.T) {
	repo := skillstest.GitServer(t, skillstest.Auth{})
	repo.Symlink("/etc/passwd", "s/leak")
	c := repo.Commit(map[string]string{"s/SKILL.md": skillMD})
	_, err := fetcher(t, hostOf(repo.URL), nil, nil).Fetch(t.Context(), api.SkillSource{Git: &api.GitSource{URL: repo.URL, Commit: c, Path: "s"}})
	require.ErrorContains(t, err, "not a regular file")
}

// An OCI artifact's one layer (plain or gzipped tar) gives the canonical
// bundle; a moved tag gives another digest, never the same digest with
// other bytes.
func TestFetchOCI(t *testing.T) {
	ctx := t.Context()
	auth := skillstest.Auth{User: "bot", Password: "reg-token"}
	host := skillstest.Registry(t, auth)
	files := map[string]string{"SKILL.md": skillMD}
	manifest := skillstest.PushArtifact(ctx, t, host+"/skills/api-standard:1.0", auth, MediaTypeSkillLayer, skillstest.TarOf(t, files))

	want, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte(skillMD)}})
	require.NoError(t, err)
	f := fetcher(t, host, &Credential{UsernameEnv: "U", PasswordEnv: "P"}, secrets{"U": "bot", "P": "reg-token"})
	got, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/api-standard:1.0"})
	require.NoError(t, err)
	require.Equal(t, want.Digest, got.Bundle.Digest)
	require.Equal(t, manifest, got.Resolved)

	byDigest, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/api-standard@" + manifest})
	require.NoError(t, err)
	require.Equal(t, want.Digest, byDigest.Bundle.Digest)

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(skillstest.TarOf(t, map[string]string{"SKILL.md": skillMD + "v2\n"}))
	require.NoError(t, zw.Close())
	skillstest.PushArtifact(ctx, t, host+"/skills/api-standard:1.0", auth, MediaTypeSkillLayer+"+gzip", gz.Bytes())
	moved, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/api-standard:1.0"})
	require.NoError(t, err)
	require.NotEqual(t, want.Digest, moved.Bundle.Digest, "the tag moved: other bytes, other digest")

	t.Run("no credentials", func(t *testing.T) {
		_, err := fetcher(t, host, nil, nil).Fetch(ctx, api.SkillSource{OCI: host + "/skills/api-standard:1.0"})
		require.Error(t, err)
	})
	t.Run("two layers", func(t *testing.T) {
		skillstest.PushArtifact(ctx, t, host+"/skills/two:1", auth, MediaTypeSkillLayer, skillstest.TarOf(t, files), skillstest.TarOf(t, files))
		_, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/two:1"})
		require.ErrorContains(t, err, "exactly one layer")
	})
	t.Run("other media type", func(t *testing.T) {
		skillstest.PushArtifact(ctx, t, host+"/skills/odd:1", auth, types.MediaType("application/zip"), []byte("PK"))
		_, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/odd:1"})
		require.ErrorContains(t, err, "not a skill bundle")
	})
	t.Run("no tag", func(t *testing.T) {
		_, err := f.Fetch(ctx, api.SkillSource{OCI: host + "/skills/api-standard"})
		require.ErrorContains(t, err, "name a tag or a digest")
	})
}

func TestSourcesConfigValidate(t *testing.T) {
	require.NoError(t, SourcesConfig{}.Validate())
	require.False(t, SourcesConfig{}.Enabled())
	require.ErrorContains(t, SourcesConfig{AllowedHosts: []string{"Git.Example.com"}}.Validate(), "lowercase")
	require.ErrorContains(t, SourcesConfig{AllowedHosts: []string{"a.example"}, Credentials: map[string]Credential{"b.example": {PasswordEnv: "X"}}}.Validate(), "not in allowedHosts")
	require.ErrorContains(t, SourcesConfig{AllowedHosts: []string{"a.example"}, Credentials: map[string]Credential{"a.example": {}}}.Validate(), "passwordEnv")
}
