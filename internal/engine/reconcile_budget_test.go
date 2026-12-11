package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func ptr(f float64) *float64 { return &f }

// DESIGN §16.2: remaining = min(nodeCap − nodeCost, runCap − runCost).
func TestReconcileBudget(t *testing.T) {
	ready := func(cost float64, raised *float64) Node {
		n := nd("n1", "design", 1, api.NodeAgent, NodeReady)
		n.CostUSD, n.BudgetUSD = cost, raised
		return n
	}
	runCost := func(cost float64, raised *float64) Run {
		r := run(RunRunning)
		r.CostUSD, r.BudgetUSD = cost, raised
		return r
	}
	caps := withPolicy(map[string]any{"budget": map[string]any{"nodeUsdMax": 2.0, "runUsdMax": 10.0}})
	maxUSD := func(t *testing.T, d Decision) any {
		t.Helper()
		require.Len(t, d.EnqueueTasks, 1)
		b, ok := d.EnqueueTasks[0].JobSpec["budget"].(map[string]any)
		if !ok {
			return nil
		}
		return b["maxUsd"]
	}
	for _, c := range []tcase{
		{name: "no ceilings: no budget section", state: RunState{Run: run(RunRunning), Nodes: []Node{ready(5, nil)}},
			check: func(t *testing.T, d Decision) { require.Nil(t, maxUSD(t, d)) }},
		{name: "node ceiling minus node cost", snap: caps,
			state: RunState{Run: runCost(1, nil), Nodes: []Node{ready(0.5, nil)}},
			check: func(t *testing.T, d Decision) { require.InDelta(t, 1.5, maxUSD(t, d), 1e-9) }},
		{name: "run ceiling is the tighter one", snap: caps,
			state: RunState{Run: runCost(9.25, nil), Nodes: []Node{ready(0, nil)}},
			check: func(t *testing.T, d Decision) { require.InDelta(t, 0.75, maxUSD(t, d), 1e-9) }},
		{name: "exhausted node ceiling blocks the node", snap: caps,
			state: RunState{Run: runCost(2, nil), Nodes: []Node{ready(2, nil)}},
			check: func(t *testing.T, d Decision) {
				require.Empty(t, d.EnqueueTasks)
				tr := onlyTransition(t, d, "n1", NodeBlocked)
				require.Equal(t, ErrCodeBudget, tr.Error.Code)
				require.Contains(t, tr.Error.Message, "node spent $2.00 of $2.00")
				require.False(t, tr.Start || tr.Finish)
				require.Len(t, d.Events, 1)
				ev := d.Events[0]
				require.Equal(t, EventBudgetExceeded, ev.Type)
				require.Equal(t, "run/r1/node/design", ev.Subject)
				require.InDelta(t, 2.0, ev.Data["nodeCapUsd"], 1e-9)
				require.InDelta(t, 10.0, ev.Data["runCapUsd"], 1e-9)
				require.Nil(t, d.RunTransition, "a blocked node keeps the run running")
			}},
		{name: "exhausted run ceiling blocks too", snap: caps,
			state: RunState{Run: runCost(10.5, nil), Nodes: []Node{ready(0, nil)}},
			check: func(t *testing.T, d Decision) { onlyTransition(t, d, "n1", NodeBlocked) }},
		{name: "a raised node ceiling replaces the policy value", snap: caps,
			state: RunState{Run: runCost(2, nil), Nodes: []Node{ready(2, ptr(3))}},
			check: func(t *testing.T, d Decision) { require.InDelta(t, 1.0, maxUSD(t, d), 1e-9) }},
		{name: "a raised run ceiling replaces the policy value", snap: caps,
			state: RunState{Run: runCost(10, ptr(12)), Nodes: []Node{ready(0, nil)}},
			check: func(t *testing.T, d Decision) { require.InDelta(t, 2.0, maxUSD(t, d), 1e-9) }},
		{name: "a blocked node stays blocked and the run waits", snap: caps,
			state: RunState{Run: runCost(2, nil), Nodes: []Node{func() Node {
				n := nd("n1", "design", 1, api.NodeAgent, NodeBlocked)
				n.CostUSD = 2
				return n
			}()}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "earlier visits count towards the node", snap: caps,
			state: RunState{Run: runCost(2, nil), Nodes: []Node{
				func() Node { n := nd("n0", "design", 1, api.NodeAgent, NodeSucceeded); n.CostUSD = 1.5; return n }(),
				func() Node { n := ready(0.5, nil); n.Visit = 2; return n }()}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeBlocked)
				require.Contains(t, tr.Error.Message, "node spent $2.00 of $2.00")
			}},
		{name: "a ceiling raised on an earlier visit still applies", snap: caps,
			state: RunState{Run: runCost(2, nil), Nodes: []Node{
				func() Node {
					n := nd("n0", "design", 1, api.NodeAgent, NodeSucceeded)
					n.CostUSD = 2
					n.BudgetUSD = ptr(4)
					return n
				}(),
				func() Node { n := ready(0, nil); n.Visit = 2; return n }()}},
			check: func(t *testing.T, d Decision) { require.InDelta(t, 2.0, maxUSD(t, d), 1e-9) }},
		{name: "scripts are not budgeted", snap: caps,
			state: RunState{Run: runCost(10, nil), Nodes: []Node{nd("n1", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) { require.Nil(t, maxUSD(t, d)) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := testSnapshot()
			if c.snap != nil {
				c.snap(&snap)
			}
			c.check(t, reconcile(t, snap, c.state, t0))
		})
	}
}
