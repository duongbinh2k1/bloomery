//go:build integration

package api

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	"github.com/duongbinh2k1/bloomery/internal/skills/skillstest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	artifactfs "github.com/duongbinh2k1/bloomery/plugins/artifact-fs"
)

type envSecrets map[string]string

func (s envSecrets) Secret(_ context.Context, name string) (string, error) { return s[name], nil }

func mustParse(t *testing.T, kind, scope, name string) api.Object {
	t.Helper()
	obj, err := fromProto(res(t, kind, scope, name, map[string]any{}))
	require.NoError(t, err)
	return obj
}

// TestApplyFetchesSkillSource (ADR 0076): Apply fetches a Skill's git
// source outside admission, refuses a digest the source does not resolve
// to (naming the one it does), records the applier as the pusher, and
// does not fetch again once the source is recorded.
func TestApplyFetchesSkillSource(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	arts, err := artifactfs.New(artifactfs.Config{Dir: t.TempDir()})
	require.NoError(t, err)
	skillStore := skills.NewStore(arts)
	svc := resource.NewService(st, resource.Options{Hooks: []resource.AdmissionHook{skillStore}})

	auth := skillstest.Auth{User: "bot", Password: "tok"}
	repo := skillstest.GitServer(t, auth)
	commit := repo.Commit(map[string]string{"api/SKILL.md": "---\nname: api-standard\ndescription: d\n---\nbody\n"})
	host := strings.Split(strings.TrimPrefix(repo.URL, "http://"), "/")[0]
	fetcher, err := skills.NewFetcher(skills.SourcesConfig{AllowedHosts: []string{host},
		Credentials: map[string]skills.Credential{host: {UsernameEnv: "U", PasswordEnv: "P"}}}, envSecrets{"U": "bot", "P": "tok"})
	require.NoError(t, err)
	h := NewResourceHandler(svc, discard).WithSkills(skillStore)

	actx := authn.WithSubject(ctx, authz.Subject{ID: "pat"})
	applySkill := func(digest string) error {
		spec := map[string]any{"owners": []any{"olga"},
			"source": map[string]any{"git": map[string]any{"url": repo.URL, "commit": commit, "path": "api"}}}
		if digest != "" {
			spec["digest"] = digest
		}
		_, err := h.Apply(actx, connect.NewRequest(&bloomeryv1.ApplyRequest{Resource: res(t, api.KindSkill, "org", "api-standard", spec)}))
		return err
	}
	_, err = svc.Apply(ctx, "root", mustParse(t, api.KindOrganization, "", "acme"), false)
	require.NoError(t, err)

	err = applySkill("")
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "no fetcher configured")
	h.WithSkillSources(fetcher)

	err = applySkill("")
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	require.ErrorContains(t, err, "resolves to bundle sha256:")
	digest := "sha256:" + strings.SplitN(strings.SplitN(err.Error(), "resolves to bundle sha256:", 2)[1], ";", 2)[0]

	err = applySkill("sha256:" + strings.Repeat("0", 64))
	require.ErrorContains(t, err, "the tag moved or the content differs")

	require.NoError(t, applySkill(digest))
	r, err := svc.SkillReviews(ctx, "root", "org")
	require.NoError(t, err)
	require.Len(t, r, 1)
	require.Equal(t, "pat", r[0].PushedBy, "the user whose apply fetched the bundle is its pusher")
	require.Equal(t, "git+"+repo.URL+"@"+commit+"//api", r[0].Origin)

	// Recorded: a later apply does not fetch (the fetcher is gone).
	h.WithSkillSources(nil)
	require.NoError(t, applySkill(digest))
}
