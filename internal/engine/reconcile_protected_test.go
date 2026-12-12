package engine

import (
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestReconcileProtectedReview(t *testing.T) {
	review := &ProtectedReview{Files: []string{".golangci.yml"}, Roles: []string{"QA", "SA"}}
	task := Task{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Attempt: 1, Outputs: map[string]any{"ok": true}, ProtectedReview: review}
	waiting := nd("n1", "design", 1, api.NodeAgent, NodeWaitingApproval)
	approve := func(user, role string) Approval {
		return Approval{NodeID: "n1", UserID: user, Decision: DecisionApprove, Role: role, CreatedAt: t0}
	}
	cases := []struct {
		name  string
		state RunState
		check func(*testing.T, Decision)
	}{
		{name: "a succeeded task with protected changes waits for review",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeRunning)}, Tasks: []Task{task}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeWaitingApproval)
				require.Empty(t, d.CreateNodes, "nothing after the node runs before the review")
			}},
		{name: "one role approved is not enough",
			state: RunState{Run: run(RunRunning), Nodes: []Node{waiting}, Tasks: []Task{task}, Approvals: []Approval{approve("sam", "SA")}},
			check: func(t *testing.T, d Decision) { require.Empty(t, d.Transitions) }},
		{name: "an approval without a required role does not count",
			state: RunState{Run: run(RunRunning), Nodes: []Node{waiting}, Tasks: []Task{task},
				Approvals: []Approval{approve("sam", "SA"), approve("x", "")}},
			check: func(t *testing.T, d Decision) { require.Empty(t, d.Transitions) }},
		{name: "every role approved: the node succeeds and the run moves on",
			state: RunState{Run: run(RunRunning), Nodes: []Node{waiting}, Tasks: []Task{task},
				Approvals: []Approval{approve("sam", "SA"), approve("quinn", "QA")}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeSucceeded)
				require.Equal(t, true, tr.Outputs["ok"], "the task's outputs are kept")
				require.Equal(t, map[string]any{"files": []any{".golangci.yml"}, "approvedBy": []any{"quinn", "sam"}},
					tr.Outputs["protectedReview"])
				spawned(t, d, "review", 1)
			}},
		{name: "a rejection fails the node and the run",
			state: RunState{Run: run(RunRunning), Nodes: []Node{waiting}, Tasks: []Task{task},
				Approvals: []Approval{approve("sam", "SA"), {NodeID: "n1", UserID: "quinn", Decision: DecisionReject, Comment: "keep the rule", CreatedAt: t0}}},
			check: func(t *testing.T, d Decision) {
				e := onlyTransition(t, d, "n1", NodeFailed).Error
				require.Equal(t, ErrCodeProtectedRejected, e.Code)
				require.Contains(t, e.Message, "quinn rejected the change to protected path(s) .golangci.yml: keep the rule")
				runTo(t, d, RunFailed)
			}},
		{name: "a task without protected changes succeeds as before",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeRunning)},
				Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Attempt: 1}}},
			check: func(t *testing.T, d Decision) { onlyTransition(t, d, "n1", NodeSucceeded) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, reconcile(t, testSnapshot(), tc.state, t0))
		})
	}
}
