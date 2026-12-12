package runs

import (
	"math"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
)

// Policy fields of reviewer attention (ADR 0059).
const (
	policyMinReviewSeconds = "approval.minReviewSeconds"
	policyCommentRequired  = "approval.commentRequired"
)

// checkAttention refuses an approval the run's policy finds too quick or
// without a comment (ADR 0059). The clock starts when the visit started
// waiting for approval, the one moment the server knows for every path a
// decision arrives by. Rejections are not held back: they stop the change,
// and every rejection already needs a comment.
func checkAttention(ref string, policy engine.PolicyValues, node engine.Node, decision, comment string, now time.Time) error {
	if decision != engine.DecisionApprove {
		return nil
	}
	if required, _ := policy.Values[policyCommentRequired].(bool); required && strings.TrimSpace(comment) == "" {
		return reject(ref, resource.ReasonPolicyViolation, "comment",
			"policy %s: an approval of %s needs a comment saying what was checked", policyCommentRequired, node.Key)
	}
	minSeconds, ok := number(policy.Values[policyMinReviewSeconds])
	if !ok || minSeconds <= 0 {
		return nil
	}
	ready := WaitingSince(node).Add(time.Duration(minSeconds * float64(time.Second)))
	if now.Before(ready) {
		left := int64(math.Ceil(ready.Sub(now).Seconds()))
		return reject(ref, resource.ReasonPolicyViolation, "",
			"policy %s: %s can be approved %d s after it started waiting for approval, %d s from now",
			policyMinReviewSeconds, node.Key, int64(minSeconds), left)
	}
	return nil
}

// number reads a numeric policy value: float64 once the snapshot has been
// through JSON, int straight from a merge.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}
