//go:build integration

package runnerapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// fakeRecorder records what CompleteTask hands over.
type fakeRecorder struct{ got []knowledge.ProposingTask }

func (r *fakeRecorder) Propose(_ context.Context, _ *db.Queries, t knowledge.ProposingTask, ls []knowledge.Proposal, _ time.Time) error {
	if len(ls) > 0 {
		r.got = append(r.got, t)
	}
	return nil
}

// TestCompleteWithLessons (ADR 0026 step D): lessons are recorded in the
// completion only when the node allows them and the task succeeded.
func TestCompleteWithLessons(t *testing.T) {
	rec := &fakeRecorder{}
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Lessons: rec})
	ctx := t.Context()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"Workflow","metadata":{"name":"learn","scope":"project/code"},
	  "spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go",
	    "lessons":{"max":1,"appliesTo":["unit"]}}}}}`), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)
	r1 := f.register(t, "r1")
	lesson := []knowledge.Proposal{{Title: "t", Body: "b", AppliesTo: "unit"}}

	start := func(workflow string) *Lease {
		_, err := f.runs.StartRun(ctx, "cody", "", "code", workflow, nil)
		require.NoError(t, err)
		f.settle(t)
		l, err := f.svc.Lease(ctx, r1, 0)
		require.NoError(t, err)
		require.NotNil(t, l)
		return l
	}

	l := start("learn")
	tid := audit.UUIDString(l.Task.ID)
	two := append(append([]knowledge.Proposal{}, lesson...), lesson...)
	_, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k", l.JobSpecHash, signResult(t, r1, l, Result{Succeeded: true, Lessons: two}, nil))
	require.Equal(t, resource.ReasonInvalid, reason(err), "more than the node allows")
	_, err = f.svc.Complete(ctx, r1, tid, l.LeaseID, "k", l.JobSpecHash, signResult(t, r1, l, Result{Succeeded: true, Lessons: lesson}, nil))
	require.NoError(t, err)
	require.Len(t, rec.got, 1)
	got := rec.got[0]
	require.Equal(t, "code", got.Project)
	require.Equal(t, "cody", got.Principal, "the run's principal")
	require.Equal(t, "impl", got.NodeKey)
	require.Equal(t, l.Task.ID, got.TaskID)
	require.Equal(t, 1, got.Max)
	require.Equal(t, []string{"unit"}, got.AppliesTo)

	l = start("learn")
	_, err = f.svc.Complete(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "k", l.JobSpecHash,
		signResult(t, r1, l, Result{Succeeded: false, ErrorMessage: "boom", Lessons: lesson}, nil))
	require.NoError(t, err)
	require.Len(t, rec.got, 1, "a failed task's lessons are dropped")

	l = start("build")
	_, err = f.svc.Complete(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "k", l.JobSpecHash,
		signResult(t, r1, l, Result{Succeeded: true, Lessons: lesson}, nil))
	require.Equal(t, resource.ReasonInvalid, reason(err), "the node does not allow lessons")
	require.Len(t, rec.got, 1)
}
