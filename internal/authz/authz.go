// Package authz implements scoped RBAC and job-role authorization (DESIGN §11.2).
package authz

import (
	"context"
	"fmt"
	"slices"
	"strings"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Subject is who is acting.
type Subject struct {
	// ID is the user or service account id; "anonymous" when auth is disabled.
	ID string
	// Groups are the identity provider groups the subject is in now (ADR
	// 0043).
	Groups []string
}

// GroupPrefix marks a role list entry naming an identity provider group:
// group:<name> (ADR 0043). User ids cannot contain ':'.
const GroupPrefix = "group:"

// In reports whether the subject is in a role list: named, or in a group
// the list names.
func (s Subject) In(list []string) bool {
	for _, e := range list {
		if e == s.ID {
			return true
		}
		if g, ok := strings.CutPrefix(e, GroupPrefix); ok && slices.Contains(s.Groups, g) {
			return true
		}
	}
	return false
}

// Anonymous is the subject when authentication is disabled.
var Anonymous = Subject{ID: "anonymous"}

// Action names what the subject wants to do.
type Action string

// Actions.
const (
	ActionResourceApply  Action = "resource.apply"
	ActionResourceDelete Action = "resource.delete"
	ActionResourceRead   Action = "resource.read"
	ActionRunStart       Action = "run.start"
	ActionRunRead        Action = "run.read"
	ActionRunCancel      Action = "run.cancel"
	ActionRunSignal      Action = "run.signal"
	ActionRunDecide      Action = "run.decide"   // approve/reject; the job role is checked by the run service
	ActionRunBudget      Action = "run.budget"   // raise a node's or run's budget ceiling (DESIGN §16.2)
	ActionRunnerAdmin    Action = "runner.admin" // join tokens, list and revoke runners (DESIGN §12.1)
	// ActionRunResume releases a run the engine held (ADR 0067). It is
	// org-admin only: a hold means Bloomery itself failed, and resuming
	// is for after an upgrade or a data repair.
	ActionRunResume Action = "run.resume"
	// ActionIdentityAdmin lists everyone's SCM identity links and removes
	// them; nobody can create a link for someone else (ADR 0029).
	ActionIdentityAdmin Action = "identity.admin"
	// ActionApproverMetrics reads how each person decided approvals (ADR
	// 0059). It is org-admin only, whatever the project: the figures are
	// for calibrating approval steps, not for project owners to rate the
	// people they work with.
	ActionApproverMetrics Action = "metrics.approvers"
)

// System roles (DESIGN §11.2).
const (
	RoleOrgAdmin      = "org-admin"
	RoleUnitAdmin     = "unit-admin"
	RoleProjectOwner  = "project-owner"
	RoleProjectMember = "project-member"
	RoleViewer        = "viewer"
)

// Target is what an action applies to. Scope is a metadata.scope string
// ("", "org", "unit/<path>", "project/<name>"). For a Project resource the
// scope is its unit and Name its name.
type Target struct {
	Kind  string
	Scope string
	Name  string
	// Owner is the user who owns the target, e.g. who triggered a run.
	Owner string
}

func (t Target) String() string {
	if t.Scope == "" {
		return strings.TrimSpace(t.Kind + " " + t.Name)
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s/%s", t.Kind, t.Scope, t.Name))
}

// Decision is the result of an authorization check.
type Decision struct {
	Allowed bool
	Reason  string
}

// Authorizer decides whether subject may perform action on target.
type Authorizer interface {
	Authorize(ctx context.Context, subject Subject, action Action, target Target) (Decision, error)
}

// AllowAll allows everything. Used only when authentication is disabled.
type AllowAll struct{}

// Authorize implements Authorizer.
func (AllowAll) Authorize(context.Context, Subject, Action, Target) (Decision, error) {
	return Decision{Allowed: true, Reason: "authentication disabled"}, nil
}

// Directory is the role data the RBAC authorizer reads from resources.
type Directory struct {
	OrgAdmins []string
	// UnitAdmins maps a unit path ("dev-center/team-a") to its admins.
	UnitAdmins map[string][]string
	Projects   map[string]ProjectRoles
}

// ProjectRoles are a project's bindings.
type ProjectRoles struct {
	UnitPath []string
	Owners   []string
	Members  []string
	Viewers  []string
	JobRoles map[string][]string
}

// IsMember reports whether sub may run work in the project: an owner,
// member or job-role holder (DESIGN §11.2).
func (p ProjectRoles) IsMember(sub Subject) bool {
	if sub.In(p.Owners) || sub.In(p.Members) {
		return true
	}
	for _, holders := range p.JobRoles {
		if sub.In(holders) {
			return true
		}
	}
	return false
}

// DirectorySource loads the current Directory and who is in which group.
type DirectorySource interface {
	Directory(ctx context.Context) (Directory, error)
	// Groups are the groups user is in now (ADR 0043).
	Groups(ctx context.Context, user string) ([]string, error)
	// Blocked reports a user the identity provider deactivated (ADR 0048).
	Blocked(ctx context.Context, user string) (bool, error)
}

// RBAC is the default scoped-RBAC authorizer.
type RBAC struct {
	Source DirectorySource
	// OrgAdmins are bootstrap org-admins from outside resources (the static
	// users file), so an empty installation can be configured.
	OrgAdmins []string
}

// Authorize implements Authorizer.
func (r RBAC) Authorize(ctx context.Context, sub Subject, action Action, target Target) (Decision, error) {
	blocked, err := r.Source.Blocked(ctx, sub.ID)
	if err != nil {
		return Decision{}, err
	}
	if blocked {
		return deny("%s was deactivated by the identity provider", sub.ID), nil
	}
	dir, err := r.Source.Directory(ctx)
	if err != nil {
		return Decision{}, fmt.Errorf("load role bindings: %w", err)
	}
	dir.OrgAdmins = append(slices.Clone(dir.OrgAdmins), r.OrgAdmins...)
	if sub.Groups, err = r.Source.Groups(ctx, sub.ID); err != nil {
		return Decision{}, fmt.Errorf("load groups of %s: %w", sub.ID, err)
	}
	return Evaluate(dir, sub, action, target), nil
}

// Evaluate is the pure RBAC decision.
func Evaluate(dir Directory, sub Subject, action Action, t Target) Decision {
	scope, err := api.ParseScope(t.Scope)
	if err != nil && t.Scope != "" {
		return deny("invalid scope %q", t.Scope)
	}
	units, project := scopeChain(dir, t, scope)
	admin := adminOf(dir, sub, units)

	switch action {
	case ActionResourceRead:
		return allow("authenticated users may read configuration")
	case ActionResourceApply, ActionResourceDelete:
		if admin != "" {
			return allow("%s", admin)
		}
		if project != nil && t.Kind != api.KindProject && sub.In(project.Owners) {
			return allow("project-owner")
		}
		return deny("needs an admin role over %s%s", scopeName(t.Scope), ownerHint(project, t))
	case ActionRunnerAdmin:
		if admin == RoleOrgAdmin {
			return allow("%s", admin)
		}
		return deny("managing runners needs org-admin")
	case ActionRunResume:
		if admin == RoleOrgAdmin {
			return allow("%s", admin)
		}
		return deny("resuming a held run needs org-admin")
	case ActionIdentityAdmin:
		if admin == RoleOrgAdmin {
			return allow("%s", admin)
		}
		return deny("managing other users' identity links needs org-admin")
	case ActionApproverMetrics:
		if admin == RoleOrgAdmin {
			return allow("%s", admin)
		}
		return deny("per-approver metrics need org-admin")
	}

	// Run actions need a project.
	if project == nil {
		return deny("project %q not found", t.Scope)
	}
	member := project.IsMember(sub)
	switch action {
	case ActionRunRead:
		if admin != "" || member || sub.In(project.Viewers) {
			return allow("can view the project")
		}
	case ActionRunStart, ActionRunSignal, ActionRunDecide:
		// Admins may not run or approve without being in the project (DESIGN §11.2).
		if member {
			return allow("project member")
		}
	case ActionRunBudget:
		if sub.In(project.Owners) {
			return allow("project owner")
		}
	case ActionRunCancel:
		if admin != "" || sub.In(project.Owners) || (t.Owner != "" && t.Owner == sub.ID) {
			return allow("admin, project owner or the run's trigger")
		}
	default:
		return deny("unknown action %s", action)
	}
	return deny("%s has no role allowing %s in project %s", sub.ID, action, strings.TrimPrefix(t.Scope, "project/"))
}

// scopeChain returns the unit path covering the target and its project, if any.
func scopeChain(dir Directory, t Target, scope api.Scope) ([]string, *ProjectRoles) {
	switch {
	case t.Kind == api.KindProject:
		p, ok := dir.Projects[t.Name]
		if ok {
			return p.UnitPath, &p
		}
		return scope.UnitPath, nil // a new project: its unit's admins decide
	case scope.Type == api.ScopeProject:
		if p, ok := dir.Projects[scope.Project]; ok {
			return p.UnitPath, &p
		}
		return nil, nil
	case scope.Type == api.ScopeUnit:
		// A Unit's scope is its parent, so a unit is administered from above.
		return scope.UnitPath, nil
	default:
		return nil, nil
	}
}

// adminOf returns the role making sub an admin over units, or "".
func adminOf(dir Directory, sub Subject, units []string) string {
	if sub.In(dir.OrgAdmins) {
		return RoleOrgAdmin
	}
	for i := len(units); i > 0; i-- {
		if sub.In(dir.UnitAdmins[strings.Join(units[:i], "/")]) {
			return RoleUnitAdmin
		}
	}
	return ""
}

func scopeName(scope string) string {
	if scope == "" {
		return "the organization"
	}
	return scope
}

func ownerHint(p *ProjectRoles, t Target) string {
	if p != nil && t.Kind != api.KindProject {
		return " or project-owner"
	}
	return ""
}

func allow(format string, args ...any) Decision {
	return Decision{Allowed: true, Reason: fmt.Sprintf(format, args...)}
}

func deny(format string, args ...any) Decision {
	return Decision{Allowed: false, Reason: fmt.Sprintf(format, args...)}
}
