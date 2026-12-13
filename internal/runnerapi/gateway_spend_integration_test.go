//go:build integration

package runnerapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	gatewaylitellm "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"
)

// afterUsageDelay moves the service clock past the gateway's usage delay.
func afterUsageDelay(f fx) {
	later := time.Now().Add(gatewaylitellm.DefaultUsageDelay + time.Second)
	f.svc.now = func() time.Time { return later }
}

// expire lets a lease expire and the engine requeue its task.
func expire(t *testing.T, f fx) {
	t.Helper()
	time.Sleep(700 * time.Millisecond)
	n, err := f.eng.Sweep(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	f.settle(t)
}

// Spend under a lease that expired is charged to the task once its usage
// is final, and the lease that completes adds its own (ADR 0069).
func TestEndedLeaseSpendIsCharged(t *testing.T) {
	f, fake := gatewayFixture(t, 500*time.Millisecond)
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l1.GatewayKey.Value, 0.2))
	expire(t, f)
	_, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	n, err := f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "the ended lease's usage settles after the delay")

	now := f.svc.now
	afterUsageDelay(f)
	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	task, err := f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	requireCosts(t, f, task, 0.2)
	entry := auditEntry(t, f, "task.usage_settled")
	require.Equal(t, l1.LeaseID, entry["leaseId"])
	require.InDelta(t, 0.0, entry["provisionalUsd"], 1e-9)

	f.svc.now = now
	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l2.GatewayKey.Value, 0.1))
	commit := f.pushRunBranch(t, v.Row.Branch)
	_, err = f.svc.Complete(ctx, r2, audit.UUIDString(l2.Task.ID), l2.LeaseID, "k1", l2.JobSpecHash,
		signResult(t, r2, l2, Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch}, nil))
	require.NoError(t, err)
	task, err = f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	requireCosts(t, f, task, 0.3)

	afterUsageDelay(f)
	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the completing lease's key settles too")
	task, err = f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	requireCosts(t, f, task, 0.3)
}

// A cancelled task has no CompleteTask; its spend is charged anyway
// (ADR 0069).
func TestCanceledTaskSpendIsCharged(t *testing.T) {
	f, fake := gatewayFixture(t, time.Minute)
	ctx := t.Context()
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l.GatewayKey.Value, 0.25))
	_, err = f.runs.CancelRun(ctx, "cody", audit.UUIDString(v.Row.ID), "stop")
	require.NoError(t, err)
	f.settle(t)
	_, err = f.svc.RevokeEndedLeaseKeys(ctx)
	require.NoError(t, err)
	afterUsageDelay(f)
	n, err := f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	task, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Equal(t, string(engine.TaskCanceled), task.Status)
	requireCosts(t, f, task, 0.25)
}

// A new lease's key gets what earlier leases left of the budget; with
// nothing left the task fails instead (ADR 0069).
func TestReleaseCapsKeyAtRemainingBudget(t *testing.T) {
	f, fake := gatewayFixture(t, 500*time.Millisecond)
	ctx := t.Context()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"Workflow","metadata":{"name":"capped","scope":"project/code"},
	  "spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go",
	    "policy":{"defaults":{"budget":{"nodeUsdMax":1}}}}}}}`), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)
	r1 := f.register(t, "r1")
	_, err = f.runs.StartRun(ctx, "cody", "", "code", "capped", nil)
	require.NoError(t, err)
	f.settle(t)

	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	keys := fake.Keys()
	require.Len(t, keys, 1)
	require.InDelta(t, 1.0, *keys[0].MaxBudget, 1e-9)
	require.True(t, fake.AddSpend(l1.GatewayKey.Value, 0.7))
	expire(t, f)

	fake.FailNext = 1
	_, err = f.svc.Lease(ctx, r1, 0)
	require.ErrorContains(t, err, "read an earlier lease's gateway usage", "no key with the whole budget again")
	expire(t, f)

	l3, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l3)
	var capped *float64
	for _, k := range fake.Keys() {
		if k.Value == l3.GatewayKey.Value {
			capped = k.MaxBudget
		}
	}
	require.NotNil(t, capped)
	require.InDelta(t, 0.3, *capped, 1e-9, "the new key gets what is left")
	require.True(t, fake.AddSpend(l3.GatewayKey.Value, 0.3))
	expire(t, f)

	l4, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.Nil(t, l4, "nothing is left: no lease")
	task, err := f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	require.Equal(t, string(engine.TaskFailed), task.Status)
	require.Contains(t, string(task.Error), engine.ErrCodeBudget)
	require.Contains(t, string(task.Error), "earlier leases spent the task's budget ($1.00 of $1.00)")
	entry := auditEntry(t, f, "task.budget_spent")
	require.InDelta(t, 1.0, entry["spentUsd"], 1e-9)
}

// An earlier lease's key settling after the task completed adds its
// spend but leaves the result's gatewayUsage, which is the completing
// lease's (ADR 0069).
func TestEndedLeaseSettlesAfterCompletion(t *testing.T) {
	f, fake := gatewayFixture(t, 500*time.Millisecond)
	ctx := t.Context()
	r1, r2 := f.register(t, "r1"), f.register(t, "r2")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l1, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l1.GatewayKey.Value, 0.2))
	expire(t, f)
	l2, err := f.svc.Lease(ctx, r2, time.Second)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l2.GatewayKey.Value, 0.1))
	commit := f.pushRunBranch(t, v.Row.Branch)
	_, err = f.svc.Complete(ctx, r2, audit.UUIDString(l2.Task.ID), l2.LeaseID, "k1", l2.JobSpecHash,
		signResult(t, r2, l2, Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch}, nil))
	require.NoError(t, err)
	task, err := f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	requireCosts(t, f, task, 0.1)

	afterUsageDelay(f)
	n, err := f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n, "both leases' keys settle")
	task, err = f.st.Queries().GetTask(ctx, l1.Task.ID)
	require.NoError(t, err)
	requireCosts(t, f, task, 0.3)
	var result struct {
		GatewayUsage struct {
			SpendUSD float64 `json:"spendUsd"`
		} `json:"gatewayUsage"`
	}
	require.NoError(t, json.Unmarshal(task.Result, &result))
	require.InDelta(t, 0.1, result.GatewayUsage.SpendUSD, 1e-9, "the result keeps the completing lease's usage")
}
