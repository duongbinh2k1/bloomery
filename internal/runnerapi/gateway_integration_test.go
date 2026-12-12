//go:build integration

package runnerapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	gatewaylitellm "github.com/duongbinh2k1/bloomery/plugins/gateway-litellm"
	"github.com/duongbinh2k1/bloomery/plugins/gateway-litellm/litellmtest"
)

// An agent task's lease carries a gateway key; its completion is charged
// what the gateway saw spent, not what the harness reported, and the key is
// revoked (DESIGN §16).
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

	nodes, err := f.st.Queries().ListNodes(ctx, done.RunID)
	require.NoError(t, err)
	var nc pgtype.Float8
	for _, n := range nodes {
		if n.ID == done.NodeID {
			nc, _ = n.CostUsd.Float64Value()
		}
	}
	require.InDelta(t, 0.42, nc.Float64, 1e-9, "the charge rolls up to the node")
	run, err := f.st.Queries().GetRun(ctx, done.RunID)
	require.NoError(t, err)
	rc, _ := run.CostUsd.Float64Value()
	require.InDelta(t, 0.42, rc.Float64, 1e-9, "and to the run")
}
