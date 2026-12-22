package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// withSubflow makes "later" a subflow calling a frozen review workflow
// whose run ceiling is childCap (none when 0).
func withSubflow(childCap float64) func(*Snapshot) {
	return func(s *Snapshot) {
		withNode("later", api.Node{Type: api.NodeSubflow, Workflow: "review-flow", Next: "open",
			With: map[string]any{"target": "${{ inputs.title }}", "strict": true}})(s)
		child := Snapshot{Project: s.Project, Workflow: "review-flow", Repo: s.Repo,
			Spec: api.WorkflowSpec{Start: "ok", Nodes: map[string]api.Node{"ok": {Type: api.NodeHuman}},
				Inputs: map[string]api.InputSpec{"target": {Type: "string", Required: true}, "strict": {Type: "boolean"}}},
			Policy: PolicyValues{Values: map[string]any{}}}
		if childCap > 0 {
			child.Policy.Values["budget.runUsdMax"] = childCap
		}
		s.Subflows = map[string]FrozenSubflow{"review-flow": {WorkflowRevID: "00000000-0000-0000-0000-00000000000f", Snapshot: child}}
	}
}

func subflowAt(st NodeStatus) Node { return nd("s", "later", 1, api.NodeSubflow, st) }

func TestReconcileSubflow(t *testing.T) {
	cases := []tcase{
		{name: "a ready subflow starts its child from the run's head", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.True(t, onlyTransition(t, d, "s", NodeRunning).Start)
				require.Len(t, d.StartRuns, 1)
				c := d.StartRuns[0]
				require.Equal(t, "s", c.NodeID)
				require.Equal(t, "review-flow", c.Workflow)
				require.Equal(t, "00000000-0000-0000-0000-00000000000f", c.WorkflowRevID)
				require.Equal(t, map[string]any{"target": "api", "strict": true}, c.Inputs)
				require.Equal(t, "alice", c.TriggeredBy)
				require.Equal(t, "abc123", c.Snapshot.BaseCommit, "no task pushed yet: the base commit")
				require.Nil(t, c.BudgetUSD)
				require.Empty(t, c.Snapshot.UntrustedInputs)
			}},
		{name: "a template fills an input that is not a string", snap: func(s *Snapshot) {
			withSubflow(0)(s)
			n := s.Spec.Nodes["later"]
			n.With = map[string]any{"target": "${{ inputs.title }}", "strict": "${{ inputs.title == 'api' }}", "list": "${{ [1, 2] }}"}
			s.Spec.Nodes["later"] = n
			s.Subflows["review-flow"].Snapshot.Spec.Inputs["list"] = api.InputSpec{Type: "array", Items: map[string]any{"type": "integer"}}
		},
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Len(t, d.StartRuns, 1)
				require.Equal(t, map[string]any{"target": "api", "strict": true, "list": []any{1.0, 2.0}}, d.StartRuns[0].Inputs)
			}},
		{name: "a rendered input of the wrong type fails the node", snap: func(s *Snapshot) {
			withSubflow(0)(s)
			s.Subflows["review-flow"].Snapshot.Spec.Inputs["target"] = api.InputSpec{Type: "integer"}
		},
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				e := onlyTransition(t, d, "s", NodeFailed).Error
				require.Equal(t, ErrCodeSubflowFailed, e.Code)
				require.Contains(t, e.Message, `input "target" of workflow "review-flow": /: got string, want integer`)
				require.Empty(t, d.StartRuns)
			}},
		{name: "a child of an untrusted run gets untrusted inputs", snap: func(s *Snapshot) { withSubflow(0)(s); s.Source = api.RunSourceIssue },
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				c := d.StartRuns[0]
				require.Equal(t, api.RunSourceIssue, c.Snapshot.Source)
				require.Equal(t, []string{"strict", "target"}, c.Snapshot.UntrustedInputs)
			}},
		{name: "the child's ceiling is the parent's remaining budget when lower", snap: func(s *Snapshot) {
			withSubflow(5)(s)
			withPolicy(map[string]any{"budget": map[string]any{"runUsdMax": 3.0}})(s)
		},
			state: RunState{Run: func() Run { r := run(RunRunning); r.CostUSD = 1; return r }(), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.InDelta(t, 2.0, *d.StartRuns[0].BudgetUSD, 1e-9)
			}},
		{name: "the child's own ceiling when lower", snap: withSubflow(0.5),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.InDelta(t, 0.5, *d.StartRuns[0].BudgetUSD, 1e-9)
			}},
		{name: "no budget left blocks the node instead", snap: func(s *Snapshot) {
			withSubflow(0)(s)
			withPolicy(map[string]any{"budget": map[string]any{"runUsdMax": 1.0}})(s)
		},
			state: RunState{Run: func() Run { r := run(RunRunning); r.CostUSD = 1; return r }(), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeBudget, onlyTransition(t, d, "s", NodeBlocked).Error.Code)
				require.Empty(t, d.StartRuns)
			}},
		{name: "a with that does not render fails the node", snap: func(s *Snapshot) {
			withSubflow(0)(s)
			withNode("later", api.Node{Type: api.NodeSubflow, Workflow: "review-flow", With: map[string]any{"x": "${{ inputs.missing.deep }}"}})(s)
		},
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeExpression, onlyTransition(t, d, "s", NodeFailed).Error.Code)
				require.Empty(t, d.StartRuns)
			}},
		{name: "a workflow missing from the snapshot fails the node", snap: func(s *Snapshot) { withSubflow(0)(s); s.Subflows = nil },
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeSubflowFailed, onlyTransition(t, d, "s", NodeFailed).Error.Code)
			}},
		{name: "a run that fails in the same decision starts no child", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeReady), func() Node {
				g := nd("z", "bad-gate", 1, api.NodeGate, NodeReady)
				g.ReadyAt = g.ReadyAt.Add(time.Second) // stepped after the subflow
				return g
			}()}},
			check: func(t *testing.T, d Decision) {
				runTo(t, d, RunFailed)
				onlyTransition(t, d, "s", NodeCanceled)
				require.Empty(t, d.StartRuns)
			}},
		{name: "a running child keeps the node running", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeRunning)},
				Children: []ChildRun{{ID: "c1", NodeID: "s", Status: RunRunning}}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "a succeeded child passes its outputs on", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeRunning)},
				Children: []ChildRun{{ID: "c1", NodeID: "s", Status: RunSucceeded, Outputs: map[string]any{"verdict": "ok"}}}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, map[string]any{"verdict": "ok"}, onlyTransition(t, d, "s", NodeSucceeded).Outputs)
				spawned(t, d, "open", 1)
			}},
		{name: "a failed child fails the node and the run", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Nodes: []Node{subflowAt(NodeRunning)},
				Children: []ChildRun{{ID: "c1", NodeID: "s", Status: RunFailed, Error: &Error{Code: ErrCodeRejected, Message: "no"}}}},
			check: func(t *testing.T, d Decision) {
				e := onlyTransition(t, d, "s", NodeFailed).Error
				require.Equal(t, ErrCodeSubflowFailed, e.Code)
				require.Contains(t, e.Message, "c1 failed: rejected: no")
				runTo(t, d, RunFailed)
			}},
		{name: "a child ends when its parent has finished", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Parent: &ParentRun{ID: "p", Status: RunCanceled},
				Nodes: []Node{nd("w", "open", 1, api.NodeWait, NodeWaitingSignal)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, "parent run finished", runTo(t, d, RunCanceled).Message)
				onlyTransition(t, d, "w", NodeCanceled)
			}},
		{name: "a child whose parent is running carries on", snap: withSubflow(0),
			state: RunState{Run: run(RunRunning), Parent: &ParentRun{ID: "p", Status: RunRunning},
				Nodes: []Node{nd("w", "open", 1, api.NodeWait, NodeWaitingSignal)}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "a succeeding run renders its outputs", snap: func(s *Snapshot) {
			s.Spec.Outputs = map[string]string{"verdict": "${{ nodes['strict'].outputs.decision }}", "who": "${{ run.triggeredBy }}"}
		},
			state: RunState{Run: run(RunRunning), Nodes: []Node{func() Node {
				n := nd("h", "strict", 1, api.NodeHuman, NodeSucceeded)
				n.Outputs = map[string]any{"decision": "approved"}
				return n
			}()}},
			check: func(t *testing.T, d Decision) {
				runTo(t, d, RunSucceeded)
				require.Equal(t, map[string]any{"verdict": "approved", "who": "alice"}, d.RunTransition.Outputs)
			}},
		{name: "an output that does not render fails the run", snap: func(s *Snapshot) {
			s.Spec.Outputs = map[string]string{"verdict": "${{ nodes['nope'].outputs.x }}"}
		},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("h", "strict", 1, api.NodeHuman, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				e := runTo(t, d, RunFailed)
				require.Equal(t, ErrCodeExpression, e.Code)
				require.Contains(t, e.Message, "outputs.verdict")
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			if tc.snap != nil {
				tc.snap(&snap)
			}
			tc.check(t, reconcile(t, snap, tc.state, t0.Add(time.Hour)))
		})
	}
}
