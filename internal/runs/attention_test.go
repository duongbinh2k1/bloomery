package runs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
)

func TestCheckAttention(t *testing.T) {
	waiting := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	started := waiting.Add(-time.Hour) // a task node reviewed for protected changes started long before
	node := engine.Node{Key: "review", StartedAt: &started, WaitingSince: &waiting}
	policy := func(values map[string]any) engine.PolicyValues { return engine.PolicyValues{Values: values} }
	strict := policy(map[string]any{policyMinReviewSeconds: float64(120), policyCommentRequired: true})

	for _, tc := range []struct {
		name     string
		policy   engine.PolicyValues
		node     engine.Node
		decision string
		comment  string
		after    time.Duration
		problem  string // empty: allowed
	}{
		{"no policy", policy(nil), node, engine.DecisionApprove, "", 0, ""},
		{"comment required", strict, node, engine.DecisionApprove, "", time.Hour, "policy approval.commentRequired: an approval of review needs a comment"},
		{"blank comment", strict, node, engine.DecisionApprove, " \n\t", time.Hour, "approval.commentRequired"},
		{"too soon", strict, node, engine.DecisionApprove, "ok", 30 * time.Second,
			"policy approval.minReviewSeconds: review can be approved 120 s after it started waiting for approval, 90 s from now"},
		{"rounds the wait up", strict, node, engine.DecisionApprove, "ok", 119*time.Second + 500*time.Millisecond, "1 s from now"},
		{"exactly on time", strict, node, engine.DecisionApprove, "ok", 120 * time.Second, ""},
		{"later", strict, node, engine.DecisionApprove, "ok", time.Hour, ""},
		{"rejections are not held back", strict, node, engine.DecisionReject, "", 0, ""},
		{"without a waiting stamp, from the start", strict, engine.Node{Key: "review", StartedAt: &started}, engine.DecisionApprove, "ok", time.Minute,
			"approval.minReviewSeconds"},
		{"a merged value is an int", policy(map[string]any{policyMinReviewSeconds: 60}), node, engine.DecisionApprove, "", 59 * time.Second, "1 s from now"},
		{"zero is off", policy(map[string]any{policyMinReviewSeconds: float64(0), policyCommentRequired: false}), node, engine.DecisionApprove, "", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A node without WaitingSince (an older row) is timed from
			// StartedAt.
			now := waiting.Add(tc.after)
			if tc.node.WaitingSince == nil {
				now = started.Add(tc.after)
			}
			err := checkAttention("run/x", tc.policy, tc.node, tc.decision, tc.comment, now)
			if tc.problem == "" {
				require.NoError(t, err)
				return
			}
			var ae *resource.AdmissionError
			require.ErrorAs(t, err, &ae)
			require.Equal(t, resource.ReasonPolicyViolation, ae.Reason)
			require.ErrorContains(t, err, tc.problem)
		})
	}
}
