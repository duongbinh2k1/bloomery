//go:build integration

package runnerapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// TestFetchSkillBundle (ADR 0025): the leaseholder gets the bundles its
// JobSpec names, and nothing else. (A tier 0 skill at project scope needs
// no approval.)
func TestFetchSkillBundle(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	b, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: api-standard\ndescription: d\n---\n")}})
	require.NoError(t, err)
	_, err = skills.NewStore(f.arts).Put(ctx, b.Tar)
	require.NoError(t, err)
	_, err = f.res.RecordSkillBundle(ctx, "root", b)
	require.NoError(t, err)
	other, err := skill.New([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: other\ndescription: d\n---\n")}})
	require.NoError(t, err)
	_, err = skills.NewStore(f.arts).Put(ctx, other.Tar)
	require.NoError(t, err)
	for _, doc := range []string{
		`{"kind":"Skill","metadata":{"name":"api-standard","scope":"project/code"},"spec":{"digest":"` + b.Digest + `"}}`,
		`{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","skills":["api-standard"]}}`,
	} {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err)
	}
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	_, err = f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	tid := audit.UUIDString(l.Task.ID)

	got, err := f.svc.FetchSkillBundle(ctx, r1, tid, l.LeaseID, b.Digest)
	require.NoError(t, err)
	require.Equal(t, b.Tar, got)

	_, err = f.svc.FetchSkillBundle(ctx, r1, tid, l.LeaseID, other.Digest)
	require.Equal(t, resource.ReasonForbidden, reason(err), "stored, but not in this task's JobSpec")
	_, err = f.svc.FetchSkillBundle(ctx, r1, tid, l.LeaseID, "sha256:"+strings.Repeat("0", 64))
	require.Equal(t, resource.ReasonForbidden, reason(err))
	_, err = f.svc.FetchSkillBundle(ctx, r2, tid, l.LeaseID, b.Digest)
	require.ErrorIs(t, err, ErrLeaseLost, "only the leaseholder")
}
