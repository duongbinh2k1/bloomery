package engine

import (
	"fmt"
	"slices"
	"strings"
)

// ErrCodeProtectedRejected fails a node whose protected changes a
// reviewer rejected (ADR 0040).
const ErrCodeProtectedRejected = "protected_change_rejected"

// awaitReview moves a running task node whose succeeded task changed
// protected paths under review to waiting_approval (ADR 0040).
func (b *builder) awaitReview(n Node) {
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeWaitingApproval})
}

// stepReview decides a task node waiting for review of its protected
// changes: a rejection fails it, one approval per role lets it succeed.
// Which role an approval counts for was settled when it was recorded.
func (b *builder) stepReview(n Node, t Task) (done bool) {
	r := t.ProtectedReview
	covered := map[string][]string{}
	for _, a := range b.st.Approvals {
		if a.NodeID != n.ID {
			continue
		}
		if a.Decision == DecisionReject {
			msg := fmt.Sprintf("%s rejected the change to protected path(s) %s", a.UserID, strings.Join(r.Files, ", "))
			if c := strings.TrimSpace(a.Comment); c != "" {
				msg += ": " + c
			}
			b.failNode(n, &Error{Code: ErrCodeProtectedRejected, Message: msg})
			return false
		}
		if a.Decision == DecisionApprove && slices.Contains(r.Roles, a.Role) {
			covered[a.Role] = append(covered[a.Role], a.UserID)
		}
	}
	var by []string
	for _, role := range r.Roles {
		users, ok := covered[role]
		if !ok {
			return false
		}
		by = append(by, users...)
	}
	slices.Sort(by)
	out := map[string]any{}
	for k, v := range orEmpty(t.Outputs) {
		out[k] = v
	}
	out["protectedReview"] = map[string]any{"files": toAny(r.Files), "approvedBy": toAny(slices.Compact(by))}
	b.succeed(n, out, false)
	return true
}
