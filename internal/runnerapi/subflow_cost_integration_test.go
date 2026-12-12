//go:build integration

package runnerapi

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// ADR 0044: a charge in a child run counts on the child's node and run,
// and on the parent's subflow node and run.
func TestCostRollsUpThroughSubflow(t *testing.T) {
	f := setup(t, Options{})
	ctx := t.Context()
	require.NoError(t, f.apply(t,
		`{"kind":"Workflow","metadata":{"name":"inner","scope":"project/code"},"spec":{"start":"hold","nodes":{"hold":{"type":"wait","signal":"go"}}}}`,
		`{"kind":"Workflow","metadata":{"name":"outer","scope":"project/code"},"spec":{"start":"call","nodes":{"call":{"type":"subflow","workflow":"inner"}}}}`))
	v, err := f.runs.StartRun(ctx, "cody", "", "code", "outer", nil)
	require.NoError(t, err)
	f.settle(t)
	v, err = f.runs.GetRun(ctx, "cody", v.State.Run.ID)
	require.NoError(t, err)
	require.Len(t, v.State.Children, 1)
	c, err := f.runs.GetRun(ctx, "cody", v.State.Children[0].ID)
	require.NoError(t, err)

	childNode := c.State.Nodes[0]
	var cost pgtype.Numeric
	require.NoError(t, cost.Scan("0.40"))
	require.NoError(t, f.st.InTx(ctx, func(q *db.Queries) error {
		return rollUpCost(ctx, q, db.Task{RunID: c.Row.ID, NodeID: mustUUID(t, childNode.ID)}, cost)
	}))

	v, err = f.runs.GetRun(ctx, "cody", v.State.Run.ID)
	require.NoError(t, err)
	c, err = f.runs.GetRun(ctx, "cody", c.State.Run.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.40, c.State.Run.CostUSD, 1e-9)
	require.InDelta(t, 0.40, c.State.Nodes[0].CostUSD, 1e-9)
	require.InDelta(t, 0.40, v.State.Run.CostUSD, 1e-9)
	require.Equal(t, "call", v.State.Nodes[0].Key)
	require.InDelta(t, 0.40, v.State.Nodes[0].CostUSD, 1e-9, "the subflow node carries its child's spending")
}

func mustUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	id, err := engine.ParseID(s)
	require.NoError(t, err)
	return id
}
