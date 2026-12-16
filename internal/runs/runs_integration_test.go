//go:build integration

package runs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

const fixtures = `
kind: Organization
metadata: {name: acme}
spec: {admins: [root]}
---
kind: Unit
metadata: {name: dev, scope: org}
spec: {}
---
kind: Pack
metadata: {name: review-pack, scope: org}
spec: {version: 1.0.0, roles: [Reviewer]}
---
kind: Project
metadata: {name: p, scope: unit/dev}
spec:
  repo: {provider: local, url: ./x}
  owners: [owner]
  members: [mia]
  jobRoles: {Lead: [lea, lou], Dev: [dan]}
  packs: [{name: review-pack, version: ^1.0.0, roleMapping: {Reviewer: Lead}}]
---
kind: Project
metadata: {name: other, scope: unit/dev}
spec: {repo: {provider: local, url: ./y}, members: [olga]}
---
kind: Workflow
metadata: {name: pair, scope: project/p}
spec:
  start: build
  nodes:
    build: {type: gate, when: "true", then: review, else: review}
    review: {type: human, approvers: {role: Lead, count: 2}, separationOfDuties: true, next: done}
    done: {type: wait, signal: go}
---
kind: Workflow
metadata: {name: release, scope: project/p}
spec:
  start: ask
  nodes:
    ask:
      type: human
      next: done
      form: {type: object, required: [env], properties: {env: {type: string, enum: [staging, prod]}}}
    done: {type: wait, signal: go}
---
kind: Workflow
metadata: {name: w, scope: project/other}
spec:
  start: hold
  nodes:
    hold: {type: wait, signal: go}
`

type fx struct {
	svc *Service
	eng *engine.Engine
	st  *store.Store
	res *resource.Service
	az  authz.Authorizer
	// url is the database's, for tests that set up rows no query writes.
	url string
}

func setup(t *testing.T, opts ...Option) fx {
	t.Helper()
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	rbac := &authz.RBAC{OrgAdmins: []string{"bootstrap"}}
	res := resource.NewService(st, resource.Options{Authorizer: rbac})
	rbac.Source = res
	dec := yaml.NewDecoder(strings.NewReader(fixtures))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			break
		}
		doc["apiVersion"] = api.APIVersion
		obj, err := api.Parse(doc)
		require.NoError(t, err)
		_, err = res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	eng, err := engine.New(st, engine.Options{})
	require.NoError(t, err)
	return fx{svc: New(st, res, rbac, nil, opts...), eng: eng, st: st, res: res, az: rbac, url: url}
}

func (f fx) settle(t *testing.T) {
	t.Helper()
	for range 200 {
		did, err := f.eng.Step(t.Context())
		require.NoError(t, err)
		if !did {
			return
		}
	}
	t.Fatal("engine did not settle")
}

func code(err error) resource.Reason {
	var ae *resource.AdmissionError
	if errors.As(err, &ae) {
		return ae.Reason
	}
	return ""
}

// A server whose clock runs ahead of Postgres still has its runs
// reconciled at once: wakeups are due by the database's clock, the one
// workers claim by (ADR 0010). Stamped with the server's clock, this run
// waited an hour.
func TestStartRunWithServerClockAhead(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	ahead := New(f.st, f.res, f.az, func() time.Time { return time.Now().Add(time.Hour) })
	v, err := ahead.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	did, err := f.eng.Step(ctx)
	require.NoError(t, err)
	require.True(t, did, "the run's wakeup is due now")
	got, err := f.svc.GetRun(ctx, "lea", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.RunRunning, got.State.Run.Status)
}

func TestPairApprovalAndSeparationOfDuties(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	sid := v.State.Run.ID
	require.Equal(t, engine.RunPending, v.State.Run.Status)
	f.settle(t)

	// lea triggered the run: separation of duties keeps her out.
	_, err = f.svc.Approve(ctx, "lea", sid, "review", "")
	require.Equal(t, resource.ReasonForbidden, code(err))
	require.Contains(t, err.Error(), "separation of duties")
	// dan is in the project but not a Lead.
	_, err = f.svc.Approve(ctx, "dan", sid, "review", "")
	require.ErrorContains(t, err, `job role "Lead"`)

	items, err := f.svc.ListInbox(ctx, "lou", "")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 2, items[0].Required)
	require.Equal(t, "Lead", items[0].Role)
	items, err = f.svc.ListInbox(ctx, "lea", "p")
	require.NoError(t, err)
	require.Empty(t, items)

	_, err = f.svc.Approve(ctx, "lou", sid, "review", "ok")
	require.NoError(t, err)
	_, err = f.svc.Approve(ctx, "lou", sid, "review", "ok again")
	require.NoError(t, err, "the same decision twice is a no-op")
	_, err = f.svc.Reject(ctx, "lou", sid, "review", "changed my mind")
	require.Equal(t, resource.ReasonConflict, code(err))
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "lou", sid)
	require.NoError(t, err)
	require.Equal(t, engine.NodeWaitingApproval, v.State.Nodes[1].Status, "count 2: one approval is not enough")
	items, err = f.svc.ListInbox(ctx, "lou", "")
	require.NoError(t, err)
	require.Empty(t, items, "lou already decided")
}

func TestRunsAccessAndValidation(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	id := v.State.Run.ID

	_, err = f.svc.GetRun(ctx, "mia", id)
	require.Equal(t, resource.ReasonForbidden, code(err), "members of p cannot see runs of other")
	_, err = f.svc.GetRun(ctx, "root", id)
	require.NoError(t, err, "org-admins can see runs")
	_, err = f.svc.GetRun(ctx, "olga", "not-a-uuid")
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.GetRun(ctx, "olga", "00000000-0000-4000-8000-000000000000")
	require.ErrorIs(t, err, resource.ErrNotFound)

	_, err = f.svc.SendSignal(ctx, "olga", "", id, "", nil)
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.SendSignal(ctx, "olga", "", id, "go", map[string]any{"blob": strings.Repeat("x", MaxPayloadBytes)})
	require.ErrorContains(t, err, "payload")
	_, err = f.svc.SendSignal(ctx, "mia", "", id, "go", nil)
	require.Equal(t, resource.ReasonForbidden, code(err))
	s1, err := f.svc.SendSignal(ctx, "olga", "sig-1", id, "go", nil)
	require.NoError(t, err)
	s2, err := f.svc.SendSignal(ctx, "olga", "sig-1", id, "go", nil)
	require.NoError(t, err)
	require.Equal(t, s1, s2, "the same Idempotency-Key delivers the signal once")
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "olga", id)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, v.State.Run.Status)
	require.Len(t, v.State.Signals, 1)

	_, err = f.svc.CancelRun(ctx, "olga", id, "")
	require.NoError(t, err, "cancelling a finished run is a no-op")
	_, err = f.svc.CancelRun(ctx, "olga", id, strings.Repeat("r", MaxCommentLength+1))
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.Reject(ctx, "olga", id, "hold", strings.Repeat("c", MaxCommentLength+1))
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.StartRun(ctx, "olga", strings.Repeat("k", 256), "other", "w", nil)
	require.ErrorContains(t, err, "at most 255")
	_, err = f.svc.StartRun(ctx, "olga", "", "", "w", nil)
	require.Equal(t, resource.ReasonInvalid, code(err))
}

func TestStartRunIdempotentUnderConcurrency(t *testing.T) {
	f := setup(t)
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			v, err := f.svc.StartRun(context.Background(), "olga", "same-key", "other", "w", nil)
			ids[i], errs[i] = v.State.Run.ID, err
		})
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	rows, _, err := f.svc.ListRuns(t.Context(), "olga", "other", "", 0, nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
}

func TestListRunsPagesAndFilters(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	for range 5 {
		_, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
		require.NoError(t, err)
		time.Sleep(2 * time.Millisecond)
	}
	_, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)

	var seen []string
	var after *Cursor
	for {
		rows, next, err := f.svc.ListRuns(ctx, "olga", "other", "", 2, after)
		require.NoError(t, err)
		for _, r := range rows {
			seen = append(seen, r.Project)
		}
		if next == nil {
			break
		}
		after = next
	}
	require.Len(t, seen, 5)

	all, _, err := f.svc.ListRuns(ctx, "olga", "", "", 0, nil)
	require.NoError(t, err)
	require.Len(t, all, 5, "runs of projects olga cannot see are filtered out")
	all, _, err = f.svc.ListRuns(ctx, "root", "", "pending", 0, nil)
	require.NoError(t, err)
	require.Len(t, all, 6)
	_, _, err = f.svc.ListRuns(ctx, "mia", "other", "", 0, nil)
	require.Equal(t, resource.ReasonForbidden, code(err))
	_, _, err = f.svc.ListRuns(ctx, "olga", "", "", 0, &Cursor{ID: "bad"})
	require.Equal(t, resource.ReasonInvalid, code(err))
}

func TestPackRoleMapping(t *testing.T) {
	f := setup(t)
	holders, err := f.svc.roleHolders(t.Context(), "p", "review-pack", "Reviewer")
	require.NoError(t, err)
	require.Equal(t, []string{"lea", "lou"}, holders)
	holders, err = f.svc.roleHolders(t.Context(), "p", "", "Reviewer")
	require.NoError(t, err)
	require.Empty(t, holders, "a project workflow does not borrow a pack's mapping")
	holders, err = f.svc.roleHolders(t.Context(), "p", "other-pack", "Reviewer")
	require.NoError(t, err)
	require.Empty(t, holders, "only the workflow's own pack maps its roles")
	holders, err = f.svc.roleHolders(t.Context(), "p", "review-pack", "Lead")
	require.NoError(t, err)
	require.Equal(t, []string{"lea", "lou"}, holders, "job roles resolve directly")
	_, err = f.svc.roleHolders(t.Context(), "ghost", "", "Lead")
	require.ErrorIs(t, err, resource.ErrNotFound)
}

// TestSnapshotIsFrozen: changing the workflow after a run starts does not
// change the run (DESIGN §6, §9.3).
func TestSnapshotIsFrozen(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	f.settle(t)

	obj, err := api.Parse(map[string]any{"apiVersion": api.APIVersion, "kind": "Workflow",
		"metadata": map[string]any{"name": "w", "scope": "project/other"},
		"spec": map[string]any{"start": "hold", "nodes": map[string]any{
			"hold": map[string]any{"type": "wait", "signal": "other-signal"}}}})
	require.NoError(t, err)
	_, err = f.svc.resources.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)

	_, err = f.svc.SendSignal(ctx, "olga", "", v.State.Run.ID, "go", nil)
	require.NoError(t, err)
	f.settle(t)
	got, err := f.svc.GetRun(ctx, "olga", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, got.State.Run.Status, "the run still waits for the original signal")
	require.Equal(t, int64(1), got.Snap.WorkflowGeneration)

	next, err := f.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
	require.Equal(t, int64(2), next.Snap.WorkflowGeneration, "new runs use the new generation")
}

func TestSubmitFormGraphAndTasks(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "mia", "", "p", "release", nil)
	require.NoError(t, err)
	sid := v.State.Run.ID
	f.settle(t)

	items, err := f.svc.ListInbox(ctx, "dan", "p")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, InboxForm, items[0].Kind)
	require.Equal(t, "object", items[0].Form["type"])

	_, err = f.svc.Approve(ctx, "dan", sid, "ask", "")
	require.ErrorContains(t, err, "SubmitForm")
	_, err = f.svc.SubmitForm(ctx, "dan", sid, "ask", map[string]any{"env": "moon"}, "")
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.SubmitForm(ctx, "dan", sid, "ask", map[string]any{}, "")
	require.Equal(t, resource.ReasonInvalid, code(err), "env is required")
	_, err = f.svc.SubmitForm(ctx, "dan", sid, "ask", map[string]any{"env": "prod"}, "go")
	require.NoError(t, err)
	f.settle(t)

	v, err = f.svc.GetRun(ctx, "mia", sid)
	require.NoError(t, err)
	require.Equal(t, engine.NodeSucceeded, v.State.Nodes[0].Status)
	require.Equal(t, map[string]any{"env": "prod"}, v.State.Nodes[0].Outputs["form"])

	// A node without a form refuses form values.
	pv, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	_, err = f.svc.SubmitForm(ctx, "lou", pv.State.Run.ID, "review", map[string]any{"x": 1}, "")
	require.ErrorContains(t, err, "has no form")

	start, _, keys, edges := Graph(v.Snap.Spec)
	require.Equal(t, "ask", start)
	require.Equal(t, []string{"ask", "done"}, keys)
	require.Equal(t, []GraphEdge{{From: "ask", To: "done", Kind: "next"}}, edges)

	tasks, err := f.svc.ListTasks(ctx, "mia", sid)
	require.NoError(t, err)
	require.Empty(t, tasks, "human and wait nodes have no tasks")
	_, err = f.svc.ListTasks(ctx, "olga", sid)
	require.Error(t, err, "olga is not in the project")
	_, err = f.svc.TaskLogs(ctx, "mia", sid, "00000000-0000-0000-0000-000000000001", 0, 0)
	require.ErrorIs(t, err, resource.ErrNotFound)
}
