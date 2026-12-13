//go:build integration

package runs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

const budgetFixtures = `
kind: Project
metadata: {name: p, scope: unit/dev}
spec:
  repo: {provider: local, url: __REPO__}
  owners: [owner]
  members: [mia]
  jobRoles: {Lead: [lea, lou], Dev: [dan]}
  packs: [{name: review-pack, version: ^1.0.0, roleMapping: {Reviewer: Lead}}]
---
kind: AgentProfile
metadata: {name: coder, scope: unit/dev}
spec: {harness: mock, maxTurns: 5}
---
kind: SandboxTemplate
metadata: {name: box, scope: org}
spec: {image: local, isolation: process}
---
kind: Workflow
metadata: {name: spend, scope: project/p}
spec:
  start: impl
  nodes:
    impl:
      type: agent
      agent: coder
      sandbox: box
      prompt: go
      policy:
        mandatory: {budget: {nodeUsdMax: 5}}
        defaults: {budget: {nodeUsdMax: 0}}
---
kind: Workflow
metadata: {name: metered, scope: project/p}
spec:
  start: impl
  nodes:
    impl:
      type: agent
      agent: coder
      sandbox: box
      prompt: go
      policy:
        mandatory: {budget: {nodeUsdMax: 5}}
        defaults: {budget: {nodeUsdMax: 1}}
`

// DESIGN §16.2: a node out of budget is blocked(budget), shows in the
// project owner's inbox, and returns to ready once the owner raises its
// ceiling, never above the mandatory one.
func TestBudgetBlocksAndRaiseUnblocks(t *testing.T) {
	f := budgetSetup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "mia", "", "p", "spend", nil)
	require.NoError(t, err)
	snap, err := engine.DecodeSnapshot(v.Row.Snapshot)
	require.NoError(t, err)
	require.Equal(t, api.RunSourceManual, snap.Source, "ADR 0041")
	id := v.State.Run.ID
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "mia", id)
	require.NoError(t, err)
	require.Equal(t, engine.NodeBlocked, v.State.Nodes[0].Status)
	require.Equal(t, engine.ErrCodeBudget, v.State.Nodes[0].Error.Code)
	require.Equal(t, string(engine.RunRunning), v.Row.Status)

	items, err := f.svc.ListInbox(ctx, "owner", "p")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, InboxBudget, items[0].Kind)
	items, err = f.svc.ListInbox(ctx, "mia", "p")
	require.NoError(t, err)
	require.Empty(t, items, "members cannot raise budgets")

	_, err = f.svc.RaiseBudget(ctx, "mia", id, "impl", 3, "")
	require.Equal(t, resource.ReasonForbidden, code(err), "only project owners raise budgets")
	_, err = f.svc.RaiseBudget(ctx, "owner", id, "impl", 6, "")
	require.Equal(t, resource.ReasonForbidden, code(err), "above the mandatory ceiling")
	require.ErrorContains(t, err, "mandatory budget.nodeUsdMax of $5.00")
	_, err = f.svc.RaiseBudget(ctx, "owner", id, "impl", -1, "")
	require.Equal(t, resource.ReasonInvalid, code(err))
	_, err = f.svc.RaiseBudget(ctx, "owner", id, "nope", 1, "")
	require.Equal(t, resource.ReasonConflict, code(err))

	v, err = f.svc.RaiseBudget(ctx, "owner", id, "impl", 3, "approved by finance")
	require.NoError(t, err)
	require.Equal(t, engine.NodeReady, v.State.Nodes[0].Status)
	require.InDelta(t, 3.0, *v.State.Nodes[0].BudgetUSD, 1e-9)
	_, err = f.svc.RaiseBudget(ctx, "owner", id, "impl", 3, "again")
	require.NoError(t, err, "the same raise again is a no-op")

	f.settle(t)
	v, err = f.svc.GetRun(ctx, "owner", id)
	require.NoError(t, err)
	require.Equal(t, engine.NodeRunning, v.State.Nodes[0].Status, "the node runs again with the new ceiling")
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Contains(t, string(tasks[0].Jobspec), `"budget": {"maxUsd": 3}`)

	entries, err := f.st.Queries().ListAudit(ctx, db.ListAuditParams{OrgID: v.Row.OrgID, ID: 0, Limit: 1000})
	require.NoError(t, err)
	raises := 0
	for _, e := range entries {
		if e.Action == "run.budget.raise" {
			raises++
			require.Equal(t, "owner", e.Actor)
		}
	}
	require.Equal(t, 1, raises, "one audit entry per actual raise")
}

// ADR 0073: a task the model gateway stopped with the budget spent blocks
// the node instead of failing the run; a raise gives the node a second
// attempt with its own idempotency key.
func TestBudgetRefusedTaskBlocksAndRaiseRetries(t *testing.T) {
	f := budgetSetup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "mia", "", "p", "metered", nil)
	require.NoError(t, err)
	id := v.State.Run.ID
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)

	// What the runner reports for a task the gateway refused; the recorded
	// cost is still below the ceiling (usage settles later, ADR 0066).
	f.exec(t, `UPDATE tasks SET status = 'failed', finished_at = now(), cost_usd = 0.4,
		error = '{"code":"budget_exceeded","message":"the model gateway refused a call: the task''s budget is spent"}'
		WHERE id = $1`, tasks[0].ID)
	f.exec(t, `UPDATE node_instances SET cost_usd = 0.4 WHERE run_id = $1`, v.Row.ID)
	f.exec(t, `UPDATE runs SET cost_usd = 0.4 WHERE id = $1`, v.Row.ID)
	f.exec(t, `INSERT INTO run_wakeups (run_id, due_at) VALUES ($1, now()) ON CONFLICT (run_id) DO NOTHING`, v.Row.ID)
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "owner", id)
	require.NoError(t, err)
	require.Equal(t, string(engine.RunRunning), v.Row.Status, "the run is not failed")
	require.Equal(t, engine.NodeBlocked, v.State.Nodes[0].Status)
	require.Equal(t, engine.ErrCodeBudget, v.State.Nodes[0].Error.Code)
	items, err := f.svc.ListInbox(ctx, "owner", "p")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, InboxBudget, items[0].Kind)

	_, err = f.svc.RaiseBudget(ctx, "owner", id, "impl", 2, "")
	require.NoError(t, err)
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "owner", id)
	require.NoError(t, err)
	require.Equal(t, engine.NodeRunning, v.State.Nodes[0].Status)
	tasks, err = f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 2, "a second attempt")
	var second db.Task
	for _, task := range tasks {
		if task.Attempt == 2 {
			second = task
		}
	}
	require.Equal(t, "queued", second.Status)
	require.True(t, strings.HasSuffix(second.IdempotencyKey, "/2"), second.IdempotencyKey)
	require.Contains(t, string(second.Jobspec), `"budget": {"maxUsd": 1.6}`, "the raised ceiling minus what the node spent")
}

// budgetSetup applies budgetFixtures with a local repository.
func budgetSetup(t *testing.T) fx {
	t.Helper()
	f := setup(t, WithSCM(func(name string) (scm.Provider, error) {
		if name != scmlocal.Name {
			return nil, os.ErrNotExist
		}
		return scmlocal.New(scmlocal.Config{}), nil
	}))
	ctx := t.Context()
	repo := filepath.Join(t.TempDir(), "p.git")
	for _, args := range [][]string{
		{"init", "-q", "--bare", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit-tree", "-m", "init",
			"4b825dc642cb6eb9a060e54bf8d69288fbee4904"},
	} {
		out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
		require.NoError(t, err, string(out))
		if args[3] == "user.name=t" {
			ref := exec.CommandContext(ctx, "git", "-C", repo, "update-ref", "refs/heads/main", strings.TrimSpace(string(out)))
			o, err := ref.CombinedOutput()
			require.NoError(t, err, string(o))
		}
	}
	dec := yaml.NewDecoder(strings.NewReader(strings.ReplaceAll(budgetFixtures, "__REPO__", repo)))
	for {
		var doc map[string]any
		if dec.Decode(&doc) != nil {
			break
		}
		doc["apiVersion"] = api.APIVersion
		obj, err := api.Parse(doc)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	return f
}
