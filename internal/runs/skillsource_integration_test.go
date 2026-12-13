//go:build integration

package runs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// TestSkillSourceProvenance (ADR 0076): a Skill naming a source is
// admitted only once the server fetched that digest from that source; the
// fetching user counts as the pusher for separation of duties; the
// snapshot, the JobSpec and the review carry the source.
func TestSkillSourceProvenance(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	commit := strings.Repeat("ab", 20)
	src := api.SkillSource{Git: &api.GitSource{URL: "https://git.example.com/skills.git", Commit: commit, Path: "api"}}
	b, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: api-standard\ndescription: d\n---\nbody\n")}})
	require.NoError(t, err)
	doc := func(digest string) api.Object {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(`{"apiVersion":"`+api.APIVersion+`","kind":"Skill","metadata":{"name":"api-standard","scope":"unit/dev"},
			"spec":{"digest":"`+digest+`","owners":["olga","pat"],"source":{"git":{"url":"https://git.example.com/skills.git","commit":"`+commit+`","path":"api"}}}}`), &m))
		obj, err := api.Parse(m)
		require.NoError(t, err)
		return obj
	}

	// Pushed bytes are not enough: the source must be one this server
	// fetched them from.
	_, err = f.res.RecordSkillBundle(ctx, "pat", b)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", doc(b.Digest), false)
	require.Equal(t, resource.ReasonInvalid, code(err))
	require.ErrorContains(t, err, "was not fetched from")

	_, err = f.res.RecordFetchedSkillBundle(ctx, "pat", b, src.String(), commit)
	require.NoError(t, err)
	ok, err := f.res.HasSkillBundleSource(ctx, b.Digest, src.String())
	require.NoError(t, err)
	require.True(t, ok)
	_, err = f.res.Apply(ctx, "bootstrap", doc(b.Digest), false)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", doc("sha256:"+strings.Repeat("0", 64)), false)
	require.ErrorContains(t, err, "was not fetched from", "another digest was not fetched from the source")

	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","skills":["api-standard"]}}`)
	_, err = f.res.ApproveSkill(ctx, "pat", "unit/dev", "api-standard")
	require.Equal(t, resource.ReasonForbidden, code(err), "pat pushed the bundle first")
	r, err := f.res.ApproveSkill(ctx, "olga", "unit/dev", "api-standard")
	require.NoError(t, err)
	require.Equal(t, src.String(), r.Origin)

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]api.FrozenSkill{"api-standard": {Digest: b.Digest, Source: src.String()}}, v.Snap.Skills)
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
	require.Equal(t, []any{map[string]any{"name": "api-standard", "digest": b.Digest, "source": src.String()}},
		spec["agent"].(map[string]any)["skills"])
}
