package runs

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// InboxProtected is an inbox item for a task node whose agent changed
// protected paths under review (ADR 0040).
const InboxProtected = "protected_change"

// reviewOf is the protected review a waiting task node waits for.
func reviewOf(st engine.RunState, node engine.Node) (*engine.ProtectedReview, bool) {
	if node.Status != engine.NodeWaitingApproval {
		return nil, false
	}
	var best *engine.Task
	for i, t := range st.Tasks {
		if t.NodeID == node.ID && (best == nil || t.Attempt > best.Attempt) {
			best = &st.Tasks[i]
		}
	}
	if best == nil || best.ProtectedReview == nil {
		return nil, false
	}
	return best.ProtectedReview, true
}

// missingRoles are the review's roles that no approval covers yet.
func missingRoles(st engine.RunState, node engine.Node, r *engine.ProtectedReview) []string {
	var out []string
	for _, role := range r.Roles {
		if !slices.ContainsFunc(st.Approvals, func(a engine.Approval) bool {
			return a.NodeID == node.ID && a.Decision == engine.DecisionApprove && a.Role == role
		}) {
			out = append(out, role)
		}
	}
	return out
}

// reviewRole checks actor may decide a protected review and returns the
// role an approval counts for: the first missing role actor holds. Anyone
// holding a required role may reject. The person who started the run and
// the one the node ran for never decide (ADR 0040).
func (s *Service) reviewRole(ctx context.Context, actor string, row db.Run, snap engine.Snapshot, st engine.RunState,
	node engine.Node, r *engine.ProtectedReview, decision string) (string, error) {
	ref := "run/" + audit.UUIDString(row.ID)
	if actor == row.TriggeredBy || actor == node.TriggeredBy {
		return "", reject(ref, resource.ReasonForbidden, "node_key",
			"separation of duties: %s cannot review protected changes made by an agent working for them", actor)
	}
	pack := resource.SourcePack(snap.WorkflowSource)
	sub, err := s.resources.Subject(ctx, actor)
	if err != nil {
		return "", err
	}
	var held []string
	for _, role := range r.Roles {
		holders, err := s.roleHolders(ctx, row.Project, pack, role)
		if err != nil {
			return "", err
		}
		if sub.In(holders) {
			held = append(held, role)
		}
	}
	if len(held) == 0 {
		return "", reject(ref, resource.ReasonForbidden, "node_key", "%s holds none of the job roles %s that review protected changes",
			actor, strings.Join(r.Roles, ", "))
	}
	if decision == engine.DecisionReject {
		return held[0], nil
	}
	missing := missingRoles(st, node, r)
	for _, role := range held {
		if slices.Contains(missing, role) {
			return role, nil
		}
	}
	return "", reject(ref, resource.ReasonConflict, "node_key", "role(s) %s already approved; still missing: %s",
		strings.Join(held, ", "), strings.Join(missing, ", "))
}

// waitingNode finds the visit of ref waiting for a decision. A foreach
// child is named key[index]: the children of one foreach share its key.
func waitingNode(st engine.RunState, ref string) (engine.Node, error) {
	key, index := ref, -1
	if k, rest, ok := strings.Cut(ref, "["); ok && strings.HasSuffix(rest, "]") {
		i, err := strconv.Atoi(strings.TrimSuffix(rest, "]"))
		if err != nil || i < 0 {
			return engine.Node{}, fmt.Errorf("node %q: the index must be a number", ref)
		}
		key, index = k, i
	}
	var found []engine.Node
	for _, n := range st.Nodes {
		if n.Key != key || n.Status != engine.NodeWaitingApproval {
			continue
		}
		if index >= 0 && (n.ItemIndex == nil || *n.ItemIndex != index) {
			continue
		}
		found = append(found, n)
	}
	switch len(found) {
	case 0:
		return engine.Node{}, fmt.Errorf("node %q is not waiting for approval", ref)
	case 1:
		return found[0], nil
	default:
		return engine.Node{}, fmt.Errorf("several items of %q are waiting; name one as %s[index]", key, key)
	}
}

// NodeRef names a node for decisions: key, or key[index] for a foreach child.
func NodeRef(n engine.Node) string {
	if n.ItemIndex != nil {
		return fmt.Sprintf("%s[%d]", n.Key, *n.ItemIndex)
	}
	return n.Key
}
