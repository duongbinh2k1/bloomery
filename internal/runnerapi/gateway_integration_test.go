//go:build integration

package runnerapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	gatewaylitellm "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"
	"github.com/duongbinh2k1/bloomery/plugins/gateway-litellm/litellmtest"
)

// An agent task's lease carries a gateway key; its completion is charged
// what the gateway saw spent, not what the harness reported, and the key is
// revoked (DESIGN §16). Spend the gateway records late is settled once its
// UsageDelay has passed (ADR 0066).
func TestGatewayKeyPerLease(t *testing.T) {
	fake := litellmtest.New("m")
	t.Cleanup(fake.Close)
	t.Setenv("TEST_LITELLM_KEY", "m")
	gw, err := gatewaylitellm.New(t.Context(), gatewaylitellm.Config{URL: fake.URL, MasterKeyEnv: "TEST_LITELLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Lease: time.Minute, Gateway: gw})
	ctx := t.Context()
	fake.Providers = map[string][]string{"claude": {"anthropic"}}
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},`+
		`"spec":{"harness":"mock","maxTurns":7,"model":"claude"}}`), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)

	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.NotNil(t, l)
	require.NotEmpty(t, l.GatewayKey.Value)
	require.Equal(t, fake.URL, l.GatewayKey.BaseURL)
	require.Equal(t, []string{"anthropic"}, l.GatewayKey.Providers, "the lease carries the model's providers (ADR 0049)")
	keys := fake.Keys()
	require.Len(t, keys, 1)
	require.Equal(t, audit.UUIDString(l.Task.ID), keys[0].Metadata["bloomery_task_id"])
	stored, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	require.Equal(t, keys[0].Token, stored.GatewayKeyID.String, "the task keeps the key's id")
	require.NotContains(t, string(l.JobSpec), l.GatewayKey.Value, "the key is not part of the signed JobSpec")

	require.True(t, fake.AddSpend(l.GatewayKey.Value, 0.42))
	fake.HoldSpend = true // the last call's spend lands after the task completes
	require.True(t, fake.AddSpend(l.GatewayKey.Value, 0.08))
	commit := f.pushRunBranch(t, v.Row.Branch)
	res := signResult(t, r1, l, Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch,
		Usage: Usage{CostUSD: 0.01}}, nil)
	_, err = f.svc.Complete(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "k1", l.JobSpecHash, res)
	require.NoError(t, err)
	done, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	cost, err := done.CostUsd.Float64Value()
	require.NoError(t, err)
	require.InDelta(t, 0.42, cost.Float64, 1e-9, "the gateway's figure wins")
	require.Empty(t, fake.Keys(), "the key is revoked once the task completes")
	key := taskKey(t, f, done.ID)
	require.True(t, key.SettlesAt.Valid, "the figure is provisional")
	require.WithinDuration(t, done.FinishedAt.Time.Add(gatewaylitellm.DefaultUsageDelay), key.SettlesAt.Time, time.Second)
	require.InDelta(t, 0.42, float(key.ChargedUsd), 1e-9)
	requireCosts(t, f, done, 0.42)

	n, err := f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "nothing settles before the delay")
	fake.Flush()
	later := time.Now().Add(gatewaylitellm.DefaultUsageDelay + time.Second)
	f.svc.now = func() time.Time { return later }
	fake.FailNext = 1
	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err, "a failed read is retried, not an error")
	require.Zero(t, n)
	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "the failed claim waits a delay before the next read")

	later = later.Add(gatewaylitellm.DefaultUsageDelay + time.Second)
	require.NoError(t, f.st.Queries().DeleteWakeup(ctx, done.RunID))
	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	settled, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	require.False(t, taskKey(t, f, settled.ID).SettlesAt.Valid)
	requireCosts(t, f, settled, 0.50)
	woken, err := f.st.Queries().ClaimWakeups(ctx, db.ClaimWakeupsParams{DueAt: ts(later), Limit: 10})
	require.NoError(t, err)
	require.Len(t, woken, 1, "the run is woken to check its budget against the settled cost")
	var result struct {
		GatewayUsage struct {
			SpendUSD float64 `json:"spendUsd"`
		} `json:"gatewayUsage"`
	}
	require.NoError(t, json.Unmarshal(settled.Result, &result))
	require.InDelta(t, 0.50, result.GatewayUsage.SpendUSD, 1e-9, "the result shows the settled usage")
	entry := auditEntry(t, f, "task.usage_settled")
	require.InDelta(t, 0.42, entry["provisionalUsd"], 1e-9)
	require.InDelta(t, 0.50, entry["settledUsd"], 1e-9)

	n, err = f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a task settles once")
	requireCosts(t, f, settled, 0.50)
}

// A task whose usage cannot be read for a day keeps its provisional cost.
func TestGatewayUsageGivesUp(t *testing.T) {
	fake := litellmtest.New("m")
	t.Cleanup(fake.Close)
	t.Setenv("TEST_LITELLM_KEY", "m")
	gw, err := gatewaylitellm.New(t.Context(), gatewaylitellm.Config{URL: fake.URL, MasterKeyEnv: "TEST_LITELLM_KEY"}, plugin.Host{})
	require.NoError(t, err)
	f := setup(t, Options{PollInterval: 20 * time.Millisecond, Lease: time.Minute, Gateway: gw})
	ctx := t.Context()
	r1 := f.register(t, "r1")
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	f.settle(t)
	l, err := f.svc.Lease(ctx, r1, 0)
	require.NoError(t, err)
	require.True(t, fake.AddSpend(l.GatewayKey.Value, 0.3))
	commit := f.pushRunBranch(t, v.Row.Branch)
	_, err = f.svc.Complete(ctx, r1, audit.UUIDString(l.Task.ID), l.LeaseID, "k1", l.JobSpecHash,
		signResult(t, r1, l, Result{Succeeded: true, Commit: commit, Branch: v.Row.Branch}, nil))
	require.NoError(t, err)

	later := time.Now().Add(settleGiveUp + time.Minute)
	f.svc.now = func() time.Time { return later }
	fake.FailNext = 1
	n, err := f.svc.SettleUsage(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	done, err := f.st.Queries().GetTask(ctx, l.Task.ID)
	require.NoError(t, err)
	require.False(t, taskKey(t, f, done.ID).SettlesAt.Valid, "the settler stops trying")
	requireCosts(t, f, done, 0.3)
	entry := auditEntry(t, f, "task.usage_unsettled")
	require.InDelta(t, 0.3, entry["provisionalUsd"], 1e-9)
	require.Contains(t, entry["error"], "HTTP 500")
}

// taskKey is the task's only gateway key.
func taskKey(t *testing.T, f fx, task pgtype.UUID) db.GatewayKey {
	t.Helper()
	keys, err := f.st.Queries().ListTaskGatewayKeys(t.Context(), task)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	return keys[0]
}

// requireCosts checks the task's cost and its roll-up into node and run.
func requireCosts(t *testing.T, f fx, task db.Task, want float64) {
	t.Helper()
	ctx := t.Context()
	tc, _ := task.CostUsd.Float64Value()
	require.InDelta(t, want, tc.Float64, 1e-9, "task cost")
	nodes, err := f.st.Queries().ListNodes(ctx, task.RunID)
	require.NoError(t, err)
	var nc pgtype.Float8
	for _, n := range nodes {
		if n.ID == task.NodeID {
			nc, _ = n.CostUsd.Float64Value()
		}
	}
	require.InDelta(t, want, nc.Float64, 1e-9, "the charge rolls up to the node")
	run, err := f.st.Queries().GetRun(ctx, task.RunID)
	require.NoError(t, err)
	rc, _ := run.CostUsd.Float64Value()
	require.InDelta(t, want, rc.Float64, 1e-9, "and to the run")
}

// auditEntry is the data of the one audit entry with the action.
func auditEntry(t *testing.T, f fx, action string) map[string]any {
	t.Helper()
	q := f.st.Queries()
	org, err := q.GetLiveOrganization(t.Context())
	require.NoError(t, err)
	entries, err := q.ListAudit(t.Context(), db.ListAuditParams{OrgID: org.ID, ID: 0, Limit: 1000})
	require.NoError(t, err)
	var found map[string]any
	for _, e := range entries {
		if e.Action == action {
			require.Nil(t, found, "one %s entry", action)
			require.NoError(t, json.Unmarshal(e.Data, &found))
		}
	}
	require.NotNil(t, found, "no %s entry", action)
	return found
}
