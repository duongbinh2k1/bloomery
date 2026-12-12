package runs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
)

func TestWaitingNode(t *testing.T) {
	idx := func(i int) *int { return &i }
	st := engine.RunState{Nodes: []engine.Node{
		{ID: "h", Key: "review", Visit: 1, Status: engine.NodeWaitingApproval},
		{ID: "s0", Key: "stories", Visit: 1, Status: engine.NodeWaitingApproval, ItemIndex: idx(0)},
		{ID: "s1", Key: "stories", Visit: 1, Status: engine.NodeWaitingApproval, ItemIndex: idx(1)},
		{ID: "s2", Key: "stories", Visit: 1, Status: engine.NodeRunning, ItemIndex: idx(2)},
		{ID: "d", Key: "design", Visit: 1, Status: engine.NodeWaitingApproval, ItemIndex: idx(0)},
	}}
	for ref, want := range map[string]string{"review": "h", "stories[1]": "s1", "stories[0]": "s0", "design": "d"} {
		n, err := waitingNode(st, ref)
		require.NoError(t, err, ref)
		require.Equal(t, want, n.ID, ref)
	}
	for ref, msg := range map[string]string{
		"stories":     "several items of \"stories\" are waiting; name one as stories[index]",
		"stories[2]":  "is not waiting for approval",
		"stories[x]":  "the index must be a number",
		"stories[-1]": "the index must be a number",
		"review[0]":   "is not waiting for approval",
		"missing":     "is not waiting for approval",
	} {
		_, err := waitingNode(st, ref)
		require.ErrorContains(t, err, msg, ref)
	}
	require.Equal(t, "stories[1]", NodeRef(st.Nodes[2]))
	require.Equal(t, "review", NodeRef(st.Nodes[0]))
}

func TestReviewOfAndMissingRoles(t *testing.T) {
	r := &engine.ProtectedReview{Files: []string{"ci.yml"}, Roles: []string{"QA", "SA"}}
	node := engine.Node{ID: "n", Key: "design", Status: engine.NodeWaitingApproval}
	st := engine.RunState{Nodes: []engine.Node{node},
		Tasks: []engine.Task{{NodeID: "n", Attempt: 1}, {NodeID: "n", Attempt: 2, ProtectedReview: r}},
		Approvals: []engine.Approval{
			{NodeID: "n", UserID: "sam", Decision: engine.DecisionApprove, Role: "SA"},
			{NodeID: "other", UserID: "q", Decision: engine.DecisionApprove, Role: "QA"},
		}}
	got, ok := reviewOf(st, node)
	require.True(t, ok, "the latest attempt carries the review")
	require.Equal(t, r, got)
	require.Equal(t, []string{"QA"}, missingRoles(st, node, r))

	node.Status = engine.NodeRunning
	_, ok = reviewOf(st, node)
	require.False(t, ok, "only a waiting node is reviewed")

	human := engine.Node{ID: "h", Key: "review", Status: engine.NodeWaitingApproval}
	_, ok = reviewOf(st, human)
	require.False(t, ok, "a human node has no task")
}
