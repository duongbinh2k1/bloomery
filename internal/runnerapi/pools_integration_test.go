//go:build integration

package runnerapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func (f fx) apply(t *testing.T, docs ...string) error {
	t.Helper()
	for _, doc := range docs {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		if _, err := f.res.Apply(t.Context(), "bootstrap", obj, false); err != nil {
			return err
		}
	}
	return nil
}

// registerIn joins a process runner to pool, declaring labels.
func (f fx) registerIn(t *testing.T, name, pool string, labels ...string) Runner {
	t.Helper()
	tok, _, err := f.svc.CreateJoinToken(t.Context(), "root", pool, 0)
	require.NoError(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	reg, err := f.svc.Register(t.Context(), RegisterInput{JoinToken: tok, Name: name, PublicKey: der,
		Labels: labels, Harnesses: []string{"mock"}, Provider: "process", Isolation: "process"})
	require.NoError(t, err)
	require.Equal(t, pool, reg.Pool)
	r, err := f.svc.Authenticate(t.Context(), reg.Credential)
	require.NoError(t, err)
	runnerKeys.Store(r.KeyID, priv)
	return r
}

// ADR 0042: tasks run in the pool their node or project names, on a runner
// that declares every required label; pools say which projects may use
// them.
func TestLeaseHonoursPoolsAndLabels(t *testing.T) {
	f := setup(t, Options{PollInterval: 20 * time.Millisecond})
	ctx := t.Context()

	_, _, err := f.svc.CreateJoinToken(ctx, "root", "eu", 0)
	require.Equal(t, resource.ReasonReferenceNotFound, reason(err), "a join token needs an existing pool")

	require.NoError(t, f.apply(t,
		`{"kind":"RunnerPool","metadata":{"name":"eu","scope":"unit/dev"},"spec":{"allowedProjects":["code"]}}`,
		`{"kind":"RunnerPool","metadata":{"name":"closed","scope":"org"},"spec":{"allowedProjects":["other"]}}`,
		`{"kind":"Unit","metadata":{"name":"ops","scope":"org"},"spec":{}}`,
		`{"kind":"RunnerPool","metadata":{"name":"ops-only","scope":"unit/ops"},"spec":{}}`,
		`{"kind":"Workflow","metadata":{"name":"placed","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go",
		    "runsOn":{"pool":"eu","labels":["gpu"]}}}}}`,
		`{"kind":"Workflow","metadata":{"name":"closed","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{"impl":{"type":"script","run":"true","sandbox":"box","runsOn":{"pool":"closed"}}}}}`,
		`{"kind":"Workflow","metadata":{"name":"sibling","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{"impl":{"type":"script","run":"true","sandbox":"box","runsOn":{"pool":"ops-only"}}}}}`,
		`{"kind":"Workflow","metadata":{"name":"ghost","scope":"project/code"},
		  "spec":{"start":"impl","nodes":{"impl":{"type":"script","run":"true","sandbox":"box","runsOn":{"pool":"ghost"}}}}}`,
	))
	err = f.apply(t, `{"kind":"RunnerPool","metadata":{"name":"eu","scope":"org"},"spec":{}}`)
	require.Equal(t, resource.ReasonConflict, reason(err), "pool names are unique in the organization")
	err = f.apply(t, `{"kind":"Workflow","metadata":{"name":"bad","scope":"project/code"},
	  "spec":{"start":"w","nodes":{"w":{"type":"wait","signal":"x","runsOn":{"pool":"eu"}}}}}`)
	require.Equal(t, resource.ReasonInvalid, reason(err), "runsOn is only for nodes that run on runners")

	for wf, want := range map[string]resource.Reason{
		"closed": resource.ReasonForbidden, "sibling": resource.ReasonForbidden, "ghost": resource.ReasonReferenceNotFound,
	} {
		_, err := f.runs.StartRun(ctx, "cody", "", "code", wf, nil)
		require.Equal(t, want, reason(err), wf)
	}

	started, err := f.runs.StartRun(ctx, "cody", "", "code", "placed", nil)
	require.NoError(t, err)
	f.settle(t)
	v, err := f.runs.GetRun(ctx, "cody", audit.UUIDString(started.Row.ID))
	require.NoError(t, err)
	require.Len(t, v.State.Tasks, 1)
	require.Equal(t, "eu", v.State.Tasks[0].Pool, "the queued task says where it waits")
	require.Equal(t, []string{"gpu"}, v.State.Tasks[0].ReqLabels)

	for _, r := range []Runner{f.register(t, "anywhere"), f.registerIn(t, "eu-cpu", "eu", "linux")} {
		l, err := f.svc.Lease(ctx, r, 0)
		require.NoError(t, err)
		require.Nil(t, l, "%s: wrong pool or missing the gpu label", r.Name)
	}
	gpu := f.registerIn(t, "eu-gpu", "eu", "gpu", "linux")
	l, err := f.svc.Lease(ctx, gpu, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(l.JobSpec, &spec))
	require.Equal(t, map[string]any{"pool": "eu", "labels": []any{"gpu"}}, spec["runner"], "the placement is part of the signed JobSpec")
}
