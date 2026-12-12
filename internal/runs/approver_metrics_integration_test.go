//go:build integration

package runs

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

const approverMetricsFixtures = `
kind: Workflow
metadata: {name: check, scope: project/p}
spec:
  start: ask
  nodes:
    ask: {type: human, approvers: {role: Lead, count: 1}}
---
kind: Workflow
metadata: {name: outer, scope: project/p}
spec:
  start: call
  nodes:
    call: {type: subflow, workflow: check}
`

// ADR 0059: per-approver metrics over the runs a filter selects and their
// subflows, timed from when each visit started waiting, with approvals in
// quick succession counted against the person's decisions in any run; and
// only org-admins may read them.
func TestApproverMetrics(t *testing.T) {
	f := setup(t)
	applyYAML(t, f, approverMetricsFixtures)
	ctx := t.Context()

	start := func(workflow string) string {
		v, err := f.svc.StartRun(ctx, "dan", "", "p", workflow, nil)
		require.NoError(t, err)
		return v.State.Run.ID
	}
	r1, r2 := start("pair"), start("pair")
	r3, r4, r5 := start("release"), start("release"), start("release")
	outer := start("outer")
	f.settle(t)
	ov, err := f.svc.GetRun(ctx, "dan", outer)
	require.NoError(t, err)
	child := childOf(t, ov, "call")

	// Every human visit started waiting at t0, except r5's, recorded
	// before waiting_since existed.
	t0 := time.Now().Truncate(time.Second).Add(-time.Hour)
	conn, err := pgx.Connect(ctx, f.url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	_, err = conn.Exec(ctx, `UPDATE node_instances SET waiting_since = CASE WHEN run_id = $2 THEN NULL ELSE $1::timestamptz END
		WHERE type = 'human'`, t0, mustUUID(r5))
	require.NoError(t, err)

	q := f.st.Queries()
	decide := func(user, run, key, decision, comment string, at time.Duration) {
		t.Helper()
		v, err := f.svc.GetRun(ctx, "root", run)
		require.NoError(t, err)
		var node engine.Node
		for _, n := range v.State.Nodes {
			if n.Key == key {
				node = n
			}
		}
		require.NotEmpty(t, node.ID, "%s of %s", key, run)
		_, err = q.InsertApproval(ctx, db.InsertApprovalParams{NodeID: mustUUID(node.ID), RunID: mustUUID(run), UserID: user,
			Decision: decision, Comment: comment, CreatedAt: pgtype.Timestamptz{Time: t0.Add(at), Valid: true}})
		require.NoError(t, err)
	}
	s := time.Second
	decide("dan", r4, "ask", engine.DecisionApprove, "fine", 50*s)
	decide("lou", r3, "ask", engine.DecisionApprove, "ok", 100*s)
	decide("dan", r5, "ask", engine.DecisionApprove, "", 110*s) // 60 s after dan's last: not quick
	decide("lea", r1, "review", engine.DecisionApprove, "  ", 130*s)
	decide("lou", r1, "review", engine.DecisionApprove, "", 140*s) // 40 s after lou's last, in another workflow: quick
	decide("lea", r2, "review", engine.DecisionReject, "bad", 400*s)
	decide("lou", r2, "review", engine.DecisionApprove, "lgtm", 500*s)
	decide("lea", child, "ask", engine.DecisionApprove, "ok", 1000*s)

	rate := func(v float64, n int64) metrics.Value { return metrics.Value{Value: v, Samples: n, OK: true} }
	secs := rate
	dan := metrics.Approver{User: "dan", Decisions: 2, Approvals: 2, ApprovalsWithoutComment: 1,
		DecideSeconds: secs(50, 1), RejectRate: rate(0, 2), NoCommentRate: rate(0.5, 2), QuickRate: rate(0, 2)}
	lea := metrics.Approver{User: "lea", Decisions: 3, Approvals: 2, Rejections: 1, ApprovalsWithoutComment: 1,
		DecideSeconds: secs(400, 3), RejectRate: rate(1.0/3, 3), NoCommentRate: rate(0.5, 2), QuickRate: rate(0, 2)}
	lou := metrics.Approver{User: "lou", Decisions: 3, Approvals: 3, ApprovalsWithoutComment: 1, QuickApprovals: 1,
		DecideSeconds: secs(140, 3), RejectRate: rate(0, 3), NoCommentRate: rate(1.0/3, 3), QuickRate: rate(1.0/3, 3)}
	leaPair := metrics.Approver{User: "lea", Decisions: 2, Approvals: 1, Rejections: 1, ApprovalsWithoutComment: 1,
		DecideSeconds: secs(265, 2), RejectRate: rate(0.5, 2), NoCommentRate: rate(1, 1), QuickRate: rate(0, 1)}
	louPair := metrics.Approver{User: "lou", Decisions: 2, Approvals: 2, ApprovalsWithoutComment: 1, QuickApprovals: 1,
		DecideSeconds: secs(320, 2), RejectRate: rate(0, 2), NoCommentRate: rate(0.5, 2), QuickRate: rate(0.5, 2)}
	leaOuter := metrics.Approver{User: "lea", Decisions: 1, Approvals: 1,
		DecideSeconds: secs(1000, 1), RejectRate: rate(0, 1), NoCommentRate: rate(0, 1), QuickRate: rate(0, 1)}

	ms := metrics.New(f.st, &authz.RBAC{Source: f.res, OrgAdmins: []string{"bootstrap"}})
	for _, tc := range []struct {
		name   string
		filter metrics.Filter
		want   []metrics.Approver
	}{
		{"every run", metrics.Filter{}, []metrics.Approver{dan, lea, lou}},
		{"project", metrics.Filter{Project: "p"}, []metrics.Approver{dan, lea, lou}},
		{"workflow: quick counts decisions outside the filter", metrics.Filter{Workflow: "pair"}, []metrics.Approver{leaPair, louPair}},
		{"a subflow's decisions count for the run that called it", metrics.Filter{Workflow: "outer"}, []metrics.Approver{leaOuter}},
		{"the called workflow is not a top-level run", metrics.Filter{Workflow: "check"}, []metrics.Approver{}},
		{"other project", metrics.Filter{Project: "other"}, []metrics.Approver{}},
		{"runs created later", metrics.Filter{Since: time.Now().Add(time.Hour)}, []metrics.Approver{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ms.Approvers(ctx, "root", tc.filter)
			require.NoError(t, err)
			require.Len(t, got, len(tc.want))
			for i, w := range tc.want {
				g := got[i]
				require.InDelta(t, w.DecideSeconds.Value, g.DecideSeconds.Value, 1e-6, w.User)
				require.InDelta(t, w.RejectRate.Value, g.RejectRate.Value, 1e-9, w.User)
				require.InDelta(t, w.NoCommentRate.Value, g.NoCommentRate.Value, 1e-9, w.User)
				require.InDelta(t, w.QuickRate.Value, g.QuickRate.Value, 1e-9, w.User)
				for _, v := range []*metrics.Value{&g.DecideSeconds, &g.RejectRate, &g.NoCommentRate, &g.QuickRate,
					&w.DecideSeconds, &w.RejectRate, &w.NoCommentRate, &w.QuickRate} {
					v.Value = 0
				}
				require.Equal(t, w, g)
			}
		})
	}

	_, err = ms.Approvers(ctx, "root", metrics.Filter{Since: time.Now(), Until: time.Now().Add(-time.Hour)})
	require.ErrorIs(t, err, metrics.ErrInvalid)
	// Project owners, members and approvers may not read them, even for
	// their own project.
	for _, who := range []string{"owner", "mia", "lou", "olga"} {
		_, err = ms.Approvers(ctx, who, metrics.Filter{Project: "p"})
		require.ErrorIs(t, err, metrics.ErrForbidden, who)
	}
	_, err = ms.Process(ctx, "owner", metrics.Filter{Project: "p"})
	require.NoError(t, err, "the project's process metrics stay readable")
}
