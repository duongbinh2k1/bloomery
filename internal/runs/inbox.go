package runs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Approve records actor's approval of the waiting visit of nodeKey.
func (s *Service) Approve(ctx context.Context, actor, runID, nodeKey, comment string) (View, error) {
	return s.decide(ctx, actor, runID, nodeKey, 0, engine.DecisionApprove, comment, nil)
}

// DecideVisit records actor's decision on visit of nodeKey only: a
// decision taken from a chat message about an earlier visit is out of
// date (ADR 0037). Forms cannot be decided this way.
func (s *Service) DecideVisit(ctx context.Context, actor, runID, nodeKey string, visit int, decision, comment string) (View, error) {
	if decision != engine.DecisionApprove && decision != engine.DecisionReject {
		return View{}, reject("run/"+runID, resource.ReasonInvalid, "decision", "unknown decision %q", decision)
	}
	if decision == engine.DecisionReject && strings.TrimSpace(comment) == "" {
		return View{}, reject("run/"+runID, resource.ReasonInvalid, "comment", "a rejection needs a comment")
	}
	if visit < 1 {
		return View{}, reject("run/"+runID, resource.ReasonInvalid, "visit", "must be at least 1")
	}
	return s.decide(ctx, actor, runID, nodeKey, visit, decision, comment, nil)
}

// SubmitForm approves a human node that has a form with the values actor
// filled in; they must satisfy the node's JSON Schema and become the node's
// outputs.form (DESIGN §8.2, §11.3).
func (s *Service) SubmitForm(ctx context.Context, actor, runID, nodeKey string, values map[string]any, comment string) (View, error) {
	if values == nil {
		values = map[string]any{}
	}
	return s.decide(ctx, actor, runID, nodeKey, 0, engine.DecisionApprove, comment, values)
}

// Reject records actor's rejection; the comment is required because it
// becomes the feedback of the node the run goes back to (DESIGN §11.3).
func (s *Service) Reject(ctx context.Context, actor, runID, nodeKey, comment string) (View, error) {
	if strings.TrimSpace(comment) == "" {
		return View{}, reject("run/"+runID, resource.ReasonInvalid, "comment", "a rejection needs a comment")
	}
	return s.decide(ctx, actor, runID, nodeKey, 0, engine.DecisionReject, comment, nil)
}

// decide records a decision on the waiting visit of nodeKey; visit 0
// accepts whichever visit waits.
func (s *Service) decide(ctx context.Context, actor, id, nodeKey string, visit int, decision, comment string, form map[string]any) (View, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return View{}, reject("run", resource.ReasonInvalid, "run_id", "%v", err)
	}
	if len(comment) > MaxCommentLength {
		return View{}, reject("run/"+id, resource.ReasonInvalid, "comment", "must be at most %d characters", MaxCommentLength)
	}
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		row, snap, st, err := lockedRun(ctx, q, runID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, actor, authz.ActionRunDecide, row.Project, row.TriggeredBy); err != nil {
			return err
		}
		node, werr := waitingNode(st, nodeKey)
		if werr != nil {
			return reject("run/"+id, resource.ReasonConflict, "node_key", "%v", werr)
		}
		if visit != 0 && node.Visit != visit {
			return reject("run/"+id, resource.ReasonConflict, "visit", "visit %d of %s is over; visit %d is waiting now", visit, nodeKey, node.Visit)
		}
		role, err := s.mayDecide(ctx, actor, row, snap, st, node, decision)
		if err != nil {
			return err
		}
		formJSON, err := checkForm(id, nodeKey, snap.Spec.Nodes[node.Key].Form, decision, form)
		if err != nil {
			return err
		}
		nodeID := mustUUID(node.ID)
		prev, err := q.GetNodeApproval(ctx, db.GetNodeApprovalParams{NodeID: nodeID, UserID: actor})
		switch {
		case err == nil && prev.Decision == decision:
			return nil // the same decision again: idempotent
		case err == nil:
			return reject("run/"+id, resource.ReasonConflict, "node_key", "%s already decided %q on %s", actor, prev.Decision, nodeKey)
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("load approval: %w", err)
		}
		now := s.now()
		if err := checkAttention("run/"+id, snap.Policy, node, decision, comment, now); err != nil {
			return err
		}
		if _, err := q.InsertApproval(ctx, db.InsertApprovalParams{NodeID: nodeID, RunID: runID, UserID: actor,
			Decision: decision, Comment: comment, CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}, Form: formJSON, Role: role}); err != nil {
			return fmt.Errorf("insert approval: %w", err)
		}
		data := map[string]any{"runId": id, "node": NodeRef(node), "visit": node.Visit, "decision": decision}
		if role != "" {
			data["role"] = role
		}
		return record(ctx, q, row, actor, "run."+decision, EventApprovalRecorded, data, now)
	})
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, runID)
}

func mustUUID(s string) pgtype.UUID {
	u, err := engine.ParseID(s)
	if err != nil {
		panic(err) // ids come from rows we loaded
	}
	return u
}

// mayDecide checks the job role and separation of duties (DESIGN §11.2-11.3)
// and returns the role an approval counts for: set only on the review of
// protected changes (ADR 0040).
func (s *Service) mayDecide(ctx context.Context, actor string, row db.Run, snap engine.Snapshot, st engine.RunState, node engine.Node, decision string) (string, error) {
	if r, ok := reviewOf(st, node); ok {
		return s.reviewRole(ctx, actor, row, snap, st, node, r, decision)
	}
	return "", s.mayDecideHuman(ctx, actor, row, snap, st, node)
}

func (s *Service) mayDecideHuman(ctx context.Context, actor string, row db.Run, snap engine.Snapshot, st engine.RunState, node engine.Node) error {
	ref := "run/" + audit.UUIDString(row.ID)
	spec := snap.Spec.Nodes[node.Key]
	if spec.Approvers != nil && spec.Approvers.Role != "" {
		holders, err := s.roleHolders(ctx, row.Project, resource.SourcePack(snap.WorkflowSource), spec.Approvers.Role)
		if err != nil {
			return err
		}
		sub, err := s.resources.Subject(ctx, actor)
		if err != nil {
			return err
		}
		if !sub.In(holders) {
			return reject(ref, resource.ReasonForbidden, "node_key", "%s does not hold job role %q required to decide %s", actor, spec.Approvers.Role, node.Key)
		}
	}
	sod, _ := snap.Policy.Values["approval.separationOfDuties"].(bool)
	if spec.SeparationOfDuties || sod {
		if actor == row.TriggeredBy {
			return reject(ref, resource.ReasonForbidden, "node_key", "separation of duties: %s triggered this run", actor)
		}
		if prev, ok := previousNode(st, node); ok && prev.TriggeredBy == actor {
			return reject(ref, resource.ReasonForbidden, "node_key", "separation of duties: %s ran the previous node %s", actor, prev.Key)
		}
	}
	return nil
}

// previousNode is the node that finished last before node became ready.
func previousNode(st engine.RunState, node engine.Node) (engine.Node, bool) {
	var best engine.Node
	found := false
	for _, n := range st.Nodes {
		if n.ID == node.ID || n.FinishedAt == nil || n.FinishedAt.After(node.ReadyAt) {
			continue
		}
		if !found || n.FinishedAt.After(*best.FinishedAt) {
			best, found = n, true
		}
	}
	return best, found
}

// roleMembers are the users a role list names, directly or through a
// group they are in now (ADR 0043).
func roleMembers(ctx context.Context, q *db.Queries, holders []string, now time.Time) ([]string, error) {
	var users, groups []string
	for _, h := range holders {
		if g, ok := strings.CutPrefix(h, authz.GroupPrefix); ok {
			groups = append(groups, g)
		} else {
			users = append(users, h)
		}
	}
	if len(groups) > 0 {
		in, err := q.UsersInGroups(ctx, db.UsersInGroupsParams{Groups: groups, Now: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return nil, fmt.Errorf("look up group members: %w", err)
		}
		users = append(users, in...)
	}
	slices.Sort(users)
	return slices.Compact(users), nil
}

// roleHolders resolves a job role in project. A role of a workflow shipped
// in pack follows that pack's roleMapping only (ADR 0031): another pack may
// map a role of the same name to other people.
func (s *Service) roleHolders(ctx context.Context, project, pack, role string) ([]string, error) {
	proj, err := s.projectSpec(ctx, project)
	if err != nil {
		return nil, err
	}
	if users, ok := proj.JobRoles[role]; ok {
		return users, nil
	}
	for _, use := range proj.Packs {
		if use.Name != pack {
			continue
		}
		if mapped, ok := use.RoleMapping[role]; ok {
			return proj.JobRoles[mapped], nil
		}
	}
	return nil, nil
}

func (s *Service) projectSpec(ctx context.Context, project string) (api.ProjectSpec, error) {
	row, err := s.store.Queries().GetLiveProject(ctx, project)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ProjectSpec{}, notFound("project " + project)
	}
	if err != nil {
		return api.ProjectSpec{}, fmt.Errorf("load project: %w", err)
	}
	return api.DecodeSpec[api.ProjectSpec](api.Object{Kind: row.Kind, Spec: row.Spec})
}

// InboxItem is one decision waiting for the caller.
type InboxItem struct {
	// Kind is InboxApproval, InboxForm, InboxBudget or InboxProtected.
	Kind string
	// Form is the JSON Schema of a form item.
	Form                     map[string]any
	RunID, Project, Workflow string
	Node                     engine.Node
	Role                     string
	Required, Approvals      int
	// Files and Roles of a protected_change item: the protected paths the
	// agent changed and the roles still to approve (ADR 0040).
	Files, Roles []string
	// Artifacts are what the decision is about: the run's newest at each
	// node, item and path, newest first, at most MaxInboxArtifacts.
	Artifacts []Artifact
}

// MaxInboxArtifacts bounds the artifacts listed with an Inbox item.
const MaxInboxArtifacts = 20

// Inbox item kinds.
const (
	InboxApproval = "approval"
	InboxBudget   = "budget"
	InboxForm     = "form"
)

// ListInbox returns the approvals actor may decide now.
func (s *Service) ListInbox(ctx context.Context, actor, project string) ([]InboxItem, error) {
	rows, err := s.store.Queries().ListInboxNodes(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("list inbox: %w", err)
	}
	var out []InboxItem
	views := map[string]View{}
	artifacts := map[string][]Artifact{}
	latest := func(id pgtype.UUID) ([]Artifact, error) {
		key := audit.UUIDString(id)
		if a, ok := artifacts[key]; ok {
			return a, nil
		}
		a, err := s.latestArtifacts(ctx, id)
		artifacts[key] = a
		return a, err
	}
	for _, r := range rows {
		runID := audit.UUIDString(r.RunID)
		v, ok := views[runID]
		if !ok {
			if v, err = s.view(ctx, r.RunID); err != nil {
				return nil, err
			}
			views[runID] = v
		}
		node, ok := findNode(v.State, audit.UUIDString(r.ID))
		if !ok {
			continue
		}
		if node.Status == engine.NodeBlocked { // blocked(budget): project owners raise the ceiling
			if s.authorize(ctx, actor, authz.ActionRunBudget, r.Project, r.RunTriggeredBy) == nil {
				out = append(out, InboxItem{Kind: InboxBudget, RunID: runID, Project: r.Project, Workflow: r.Workflow, Node: node})
			}
			continue
		}
		if s.authorize(ctx, actor, authz.ActionRunDecide, r.Project, r.RunTriggeredBy) != nil {
			continue
		}
		if _, err := s.mayDecide(ctx, actor, v.Row, v.Snap, v.State, node, engine.DecisionApprove); err != nil || decided(v.State, node.ID, actor) {
			continue
		}
		arts, err := latest(r.RunID)
		if err != nil {
			return nil, err
		}
		if rv, ok := reviewOf(v.State, node); ok {
			out = append(out, InboxItem{Kind: InboxProtected, RunID: runID, Project: r.Project, Workflow: r.Workflow, Node: node,
				Files: rv.Files, Roles: missingRoles(v.State, node, rv), Required: len(rv.Roles), Approvals: approvals(v.State, node.ID),
				Artifacts: arts})
			continue
		}
		spec := v.Snap.Spec.Nodes[node.Key]
		item := InboxItem{Kind: InboxApproval, RunID: runID, Project: r.Project, Workflow: r.Workflow, Node: node,
			Required: requiredApprovals(v.Snap, spec), Approvals: approvals(v.State, node.ID), Artifacts: arts}
		if spec.Approvers != nil {
			item.Role = spec.Approvers.Role
		}
		if spec.Form != nil {
			item.Kind, item.Form = InboxForm, spec.Form
		}
		out = append(out, item)
	}
	return out, nil
}

func findNode(st engine.RunState, id string) (engine.Node, bool) {
	for _, n := range st.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return engine.Node{}, false
}

func decided(st engine.RunState, nodeID, user string) bool {
	return slices.ContainsFunc(st.Approvals, func(a engine.Approval) bool { return a.NodeID == nodeID && a.UserID == user })
}

func approvals(st engine.RunState, nodeID string) int {
	n := 0
	for _, a := range st.Approvals {
		if a.NodeID == nodeID && a.Decision == engine.DecisionApprove {
			n++
		}
	}
	return n
}

// requiredApprovals mirrors the reconciler: the node's count raised to the
// policy's approval.minApprovers.
func requiredApprovals(snap engine.Snapshot, spec api.Node) int {
	need := 1
	if spec.Approvers != nil && spec.Approvers.Count > 0 {
		need = spec.Approvers.Count
	}
	if m, ok := snap.Policy.Values["approval.minApprovers"].(float64); ok && int(m) > need {
		need = int(m)
	}
	return need
}

// WaitingSince is when the node started waiting: for approval, else
// (blocked on budget) since it started.
func WaitingSince(n engine.Node) time.Time {
	if n.WaitingSince != nil {
		return *n.WaitingSince
	}
	if n.StartedAt != nil {
		return *n.StartedAt
	}
	return n.ReadyAt
}
