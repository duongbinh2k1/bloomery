//go:build integration

package runs

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// DESIGN §22.2: process metrics over finished runs, a merged merge request
// recorded from an inbound webhook, and who may read them.
func TestProcessMetrics(t *testing.T) {
	f := setup(t)
	ctx := t.Context()

	// pair: two Leads approve, then the wait node gets its signal.
	pv, err := f.svc.StartRun(ctx, "dan", "", "p", "pair", nil)
	require.NoError(t, err)
	pair := pv.State.Run.ID
	f.settle(t)
	for _, who := range []string{"lea", "lou"} {
		_, err = f.svc.Approve(ctx, who, pair, "review", "")
		require.NoError(t, err)
	}
	f.settle(t)
	_, err = f.svc.SendSignal(ctx, "dan", "", pair, "go", nil)
	require.NoError(t, err)
	f.settle(t)

	// release: a form, still waiting for its signal at the end.
	rv, err := f.svc.StartRun(ctx, "mia", "", "p", "release", nil)
	require.NoError(t, err)
	f.settle(t)
	_, err = f.svc.SubmitForm(ctx, "dan", rv.State.Run.ID, "ask", map[string]any{"env": "prod"}, "")
	require.NoError(t, err)
	f.settle(t)

	v, err := f.svc.GetRun(ctx, "dan", pair)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, v.State.Run.Status)

	// A merge request of the pair run, merged according to a webhook.
	q := f.st.Queries()
	node := mustUUID(v.State.Nodes[0].ID)
	task, err := q.InsertTask(ctx, db.InsertTaskParams{ID: mustUUID("00000000-0000-0000-0000-0000000000aa"), NodeID: node, RunID: v.Row.ID,
		Kind: "action", Jobspec: []byte("{}"), JobspecDigest: make([]byte, 32), Attempt: 1, IdempotencyKey: "metrics-test",
		CreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, Pool: "default", ReqLabels: []string{}})
	require.NoError(t, err)
	_, err = q.InsertMergeRequest(ctx, db.InsertMergeRequestParams{RunID: v.Row.ID, NodeID: node, TaskID: task.ID, Provider: "local",
		ExternalID: "1", Url: "local://1", SourceBranch: v.Row.Branch, TargetBranch: "main", SourceSha: "abc",
		CreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}})
	require.NoError(t, err)
	_, err = f.svc.DeliverInbound(ctx, "local", "p", scm.InboundEvent{Signal: "scm.mr.merged", Branch: v.Row.Branch, MergedMR: "1"})
	require.NoError(t, err)

	rbac := &authz.RBAC{Source: f.res, OrgAdmins: []string{"bootstrap"}}
	ms := metrics.New(f.st, rbac)
	got, err := ms.Process(ctx, "mia", metrics.Filter{Project: "p"})
	require.NoError(t, err)
	require.Equal(t, int64(2), got.Runs)
	require.Equal(t, int64(1), got.SucceededRuns)
	require.Equal(t, int64(1), got.AcceptedRuns)
	require.True(t, got.LeadTime.OK)
	require.True(t, got.CostPerAccepted.OK)
	require.Equal(t, int64(2), got.ApprovalWait.Samples, "review and ask were decided")
	require.False(t, got.FirstPassRate.OK, "no agent nodes")
	require.False(t, got.ReworkAvg.OK, "nothing looped")
	require.True(t, got.AutoRate.OK)
	require.InDelta(t, 1.0, got.AutoRate.Value, 1e-9, "the gate and wait nodes needed nobody")

	got, err = ms.Process(ctx, "mia", metrics.Filter{Project: "p", Workflow: "release"})
	require.NoError(t, err)
	require.Equal(t, int64(1), got.Runs)
	require.Zero(t, got.SucceededRuns)
	got, err = ms.Process(ctx, "mia", metrics.Filter{Project: "p", Pack: "review-pack"})
	require.NoError(t, err)
	require.Equal(t, int64(2), got.Runs, "the project uses review-pack")
	got, err = ms.Process(ctx, "mia", metrics.Filter{Project: "p", Pack: "other-pack"})
	require.NoError(t, err)
	require.Zero(t, got.Runs)
	got, err = ms.Process(ctx, "mia", metrics.Filter{Project: "p", Since: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	require.Zero(t, got.Runs)

	_, err = ms.Process(ctx, "olga", metrics.Filter{Project: "p"})
	require.ErrorIs(t, err, metrics.ErrForbidden)
	_, err = ms.Process(ctx, "mia", metrics.Filter{})
	require.ErrorIs(t, err, metrics.ErrForbidden, "across projects needs org-admin")
	got, err = ms.Process(ctx, "root", metrics.Filter{})
	require.NoError(t, err)
	require.Equal(t, int64(2), got.Runs)
	_, err = ms.Process(ctx, "root", metrics.Filter{Since: time.Now(), Until: time.Now().Add(-time.Hour)})
	require.ErrorIs(t, err, metrics.ErrInvalid)
}
