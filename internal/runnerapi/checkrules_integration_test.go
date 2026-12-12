//go:build integration

package runnerapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/checkrules"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// TestCheckRulesFrozenAndFetched (ADR 0050): a run freezes the digest its
// project's pack pins when it starts; the leaseholder fetches exactly that
// bundle and nothing else.
func TestCheckRulesFrozenAndFetched(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	push := func(body string) bundle.Bundle {
		b, err := bundle.New([]bundle.File{{Path: "golangci.yml", Data: []byte(body)}})
		require.NoError(t, err)
		_, err = checkrules.NewStore(f.arts).Put(ctx, b.Tar)
		require.NoError(t, err)
		return b
	}
	apply := func(doc string) {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err)
	}
	pack := func(digest string) string {
		return `{"kind":"Pack","metadata":{"name":"go-service","scope":"org"},"spec":{"version":"1.0.0","checkRules":{"digest":"` + digest + `"}}}`
	}
	v1, v2 := push("linters: {enable: [dupl]}\n"), push("linters: {enable: [dupl, gocyclo]}\n")
	apply(pack(v1.Digest))
	apply(`{"kind":"Project","metadata":{"name":"code","scope":"unit/dev"},
	  "spec":{"repo":{"provider":"local","url":"` + f.bare + `"},"members":["cody"],"defaultBranch":"main",
	  "packs":[{"name":"go-service","version":"^1.0"}]}}`)

	r1 := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	apply(pack(v2.Digest)) // after the run started: not its rules
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	var spec struct {
		Verify struct {
			Rules []map[string]string `json:"rules"`
		} `json:"verify"`
	}
	require.NoError(t, json.Unmarshal(l.Task.Jobspec, &spec))
	require.Equal(t, []map[string]string{{"pack": "go-service", "digest": v1.Digest}}, spec.Verify.Rules)

	tid := audit.UUIDString(l.Task.ID)
	got, err := f.svc.FetchCheckRules(ctx, r1, tid, l.LeaseID, v1.Digest)
	require.NoError(t, err)
	require.Equal(t, v1.Tar, got)
	_, err = f.svc.FetchCheckRules(ctx, r1, tid, l.LeaseID, v2.Digest)
	require.Equal(t, resource.ReasonForbidden, reason(err), "stored, but not in this task's JobSpec")
	_, err = f.svc.FetchSkillBundle(ctx, r1, tid, l.LeaseID, v1.Digest)
	require.Equal(t, resource.ReasonForbidden, reason(err), "check rules are not skills")
}

// TestHoldoutFrozenAndFetched (ADR 0058): a pack's holdout is frozen when
// the run starts and reaches agent tasks' JobSpecs; the leaseholder may
// fetch that bundle, which is not a check rule bundle.
func TestHoldoutFrozenAndFetched(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()
	push := func(body string) bundle.Bundle {
		b, err := bundle.New([]bundle.File{{Path: "run.sh", Data: []byte(body)}})
		require.NoError(t, err)
		_, err = checkrules.NewStore(f.arts).Put(ctx, b.Tar)
		require.NoError(t, err)
		return b
	}
	apply := func(doc string) {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err)
	}
	pack := func(digest string) string {
		return `{"kind":"Pack","metadata":{"name":"qa","scope":"org"},"spec":{"version":"1.0.0","holdout":{"digest":"` + digest + `","run":"sh $BLOOMERY_HOLDOUT/run.sh"}}}`
	}
	v1, v2 := push("go test ./hidden/...\n"), push("go test -run Edge ./hidden/...\n")
	apply(pack(v1.Digest))
	apply(`{"kind":"Project","metadata":{"name":"code","scope":"unit/dev"},
	  "spec":{"repo":{"provider":"local","url":"` + f.bare + `"},"members":["cody"],"defaultBranch":"main",
	  "packs":[{"name":"qa","version":"^1.0"}]}}`)

	r1 := f.register(t, "r1")
	_, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	apply(pack(v2.Digest)) // after the run started: not its holdout
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	var spec struct {
		Verify struct {
			Rules    []map[string]string `json:"rules"`
			Holdouts []map[string]string `json:"holdouts"`
		} `json:"verify"`
	}
	require.NoError(t, json.Unmarshal(l.Task.Jobspec, &spec))
	require.Equal(t, []map[string]string{{"pack": "qa", "digest": v1.Digest, "run": "sh $BLOOMERY_HOLDOUT/run.sh"}}, spec.Verify.Holdouts)
	require.Empty(t, spec.Verify.Rules)

	tid := audit.UUIDString(l.Task.ID)
	got, err := f.svc.FetchCheckRules(ctx, r1, tid, l.LeaseID, v1.Digest)
	require.NoError(t, err)
	require.Equal(t, v1.Tar, got)
	_, err = f.svc.FetchCheckRules(ctx, r1, tid, l.LeaseID, v2.Digest)
	require.Equal(t, resource.ReasonForbidden, reason(err), "stored, but not in this task's JobSpec")
}
