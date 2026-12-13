package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

var dir = Directory{
	OrgAdmins:  []string{"root"},
	UnitAdmins: map[string][]string{"dev": {"uadmin"}, "dev/team-a": {"tadmin"}, "ops": {"opsadmin"}},
	Projects: map[string]ProjectRoles{
		"core": {UnitPath: []string{"dev", "team-a"}, Owners: []string{"owner"}, Members: []string{"member"},
			Viewers: []string{"viewer"}, JobRoles: map[string][]string{"QA": {"qa"}}},
	},
}

func TestEvaluate(t *testing.T) {
	cases := []struct {
		user   string
		action Action
		target Target
		allow  bool
	}{
		{"anyone", ActionResourceRead, Target{Kind: "Policy", Scope: "org"}, true},
		{"root", ActionRunnerAdmin, Target{Kind: "Runner", Scope: "org"}, true},
		{"uadmin", ActionRunnerAdmin, Target{Kind: "Runner", Scope: "org"}, false},
		{"owner", ActionRunnerAdmin, Target{Kind: "Runner", Scope: "org"}, false},
		{"root", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "org"}, true},
		{"root", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "project/core"}, true},
		{"uadmin", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "org"}, false},
		{"tadmin", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "project/core"}, false}, // admin of the project's unit
		{"owner", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "project/core"}, false},
		{"viewer", ActionApproverMetrics, Target{Kind: "Metrics", Scope: "project/core"}, false},
		{"root", ActionResourceApply, Target{Kind: "Organization", Name: "acme"}, true},
		{"uadmin", ActionResourceApply, Target{Kind: "Organization", Name: "acme"}, false},
		{"uadmin", ActionResourceApply, Target{Kind: "Unit", Scope: "unit/dev", Name: "team-b"}, true},
		{"uadmin", ActionResourceApply, Target{Kind: "Unit", Scope: "org", Name: "dev"}, false}, // a unit is administered from its parent
		{"tadmin", ActionResourceApply, Target{Kind: "Policy", Scope: "unit/dev"}, false},
		{"opsadmin", ActionResourceApply, Target{Kind: "Policy", Scope: "unit/dev/team-a"}, false},
		{"tadmin", ActionResourceApply, Target{Kind: "Project", Scope: "unit/dev/team-a", Name: "new"}, true},
		{"uadmin", ActionResourceDelete, Target{Kind: "Project", Scope: "unit/dev/team-a", Name: "core"}, true},
		{"owner", ActionResourceApply, Target{Kind: "Project", Scope: "unit/dev/team-a", Name: "core"}, false}, // owners cannot edit the project itself
		{"owner", ActionResourceApply, Target{Kind: "Workflow", Scope: "project/core", Name: "wf"}, true},
		{"member", ActionResourceApply, Target{Kind: "Workflow", Scope: "project/core", Name: "wf"}, false},
		{"tadmin", ActionResourceApply, Target{Kind: "Workflow", Scope: "project/core", Name: "wf"}, true},
		{"x", ActionResourceApply, Target{Kind: "Workflow", Scope: "project/ghost", Name: "wf"}, false},
		{"x", ActionResourceApply, Target{Kind: "Policy", Scope: "bogus"}, false},

		{"member", ActionRunStart, Target{Scope: "project/core"}, true},
		{"qa", ActionRunStart, Target{Scope: "project/core"}, true},
		{"owner", ActionRunDecide, Target{Scope: "project/core"}, true},
		{"root", ActionRunStart, Target{Scope: "project/core"}, false}, // admins cannot run without a project role
		{"tadmin", ActionRunDecide, Target{Scope: "project/core"}, false},
		{"viewer", ActionRunSignal, Target{Scope: "project/core"}, false},
		{"viewer", ActionRunRead, Target{Scope: "project/core"}, true},
		{"uadmin", ActionRunRead, Target{Scope: "project/core"}, true},
		{"stranger", ActionRunRead, Target{Scope: "project/core"}, false},
		{"member", ActionRunCancel, Target{Scope: "project/core", Owner: "member"}, true},
		{"member", ActionRunCancel, Target{Scope: "project/core", Owner: "qa"}, false},
		{"owner", ActionRunCancel, Target{Scope: "project/core", Owner: "qa"}, true},
		{"uadmin", ActionRunCancel, Target{Scope: "project/core"}, true},
		{"root", ActionRunResume, Target{Scope: "project/core"}, true},
		{"uadmin", ActionRunResume, Target{Scope: "project/core"}, false}, // a hold means Bloomery failed: org-admin only
		{"owner", ActionRunResume, Target{Scope: "project/core", Owner: "owner"}, false},
		{"member", ActionRunStart, Target{Scope: "project/ghost"}, false},
		{"member", Action("run.explode"), Target{Scope: "project/core"}, false},
	}
	for _, c := range cases {
		d := Evaluate(dir, Subject{ID: c.user}, c.action, c.target)
		require.Equalf(t, c.allow, d.Allowed, "%s %s %s: %s", c.user, c.action, c.target, d.Reason)
		require.NotEmpty(t, d.Reason)
	}
}

type fakeSource struct {
	dir     Directory
	groups  map[string][]string
	blocked map[string]bool
	err     error
}

func (f fakeSource) Directory(context.Context) (Directory, error) { return f.dir, f.err }

func (f fakeSource) Groups(_ context.Context, user string) ([]string, error) {
	return f.groups[user], nil
}

func (f fakeSource) Blocked(_ context.Context, user string) (bool, error) {
	return f.blocked[user], nil
}

// ADR 0048: a user the identity provider deactivated is denied
// everything, whatever role lists still name them.
func TestBlockedUserIsDenied(t *testing.T) {
	dir := Directory{OrgAdmins: []string{"ana"}, Projects: map[string]ProjectRoles{"core": {Owners: []string{"ana"}}}}
	r := RBAC{Source: fakeSource{dir: dir, blocked: map[string]bool{"ana": true}}, OrgAdmins: []string{"ana"}}
	for _, a := range []Action{ActionResourceRead, ActionResourceApply, ActionRunnerAdmin, ActionRunStart, ActionRunDecide} {
		d, err := r.Authorize(t.Context(), Subject{ID: "ana"}, a, Target{Scope: "project/core"})
		require.NoError(t, err)
		require.False(t, d.Allowed, a)
		require.Contains(t, d.Reason, "deactivated by the identity provider")
	}
	r.Source = fakeSource{dir: dir}
	d, err := r.Authorize(t.Context(), Subject{ID: "ana"}, ActionRunStart, Target{Scope: "project/core"})
	require.NoError(t, err)
	require.True(t, d.Allowed)
}

func TestGroupsHoldRoles(t *testing.T) {
	dir := Directory{
		OrgAdmins:  []string{"group:platform"},
		UnitAdmins: map[string][]string{"pay": {"group:/pay-leads"}},
		Projects: map[string]ProjectRoles{"core": {UnitPath: []string{"pay"}, Owners: []string{"group:core-owners"},
			Viewers: []string{"group:auditors"}, JobRoles: map[string][]string{"Dev": {"group:core-devs"}}}},
	}
	r := RBAC{Source: fakeSource{dir: dir, groups: map[string][]string{
		"ana": {"platform"}, "lee": {"/pay-leads"}, "dev": {"core-devs"}, "own": {"core-owners"},
		"aud": {"auditors"}, "eve": {"Platform", "core"}}}}
	cases := []struct {
		user   string
		action Action
		target Target
		allow  bool
	}{
		{"ana", ActionRunnerAdmin, Target{Scope: "org"}, true},
		{"lee", ActionResourceApply, Target{Kind: "Policy", Scope: "project/core"}, true},
		{"dev", ActionRunStart, Target{Scope: "project/core"}, true},
		{"own", ActionRunBudget, Target{Scope: "project/core"}, true},
		{"aud", ActionRunRead, Target{Scope: "project/core"}, true},
		{"aud", ActionRunStart, Target{Scope: "project/core"}, false},
		// Names match exactly, and a group is not a user.
		{"eve", ActionRunnerAdmin, Target{Scope: "org"}, false},
		{"eve", ActionRunStart, Target{Scope: "project/core"}, false},
	}
	for _, c := range cases {
		d, err := r.Authorize(t.Context(), Subject{ID: c.user}, c.action, c.target)
		require.NoError(t, err)
		require.Equalf(t, c.allow, d.Allowed, "%s %s %s: %s", c.user, c.action, c.target, d.Reason)
	}
	require.True(t, Subject{ID: "x", Groups: []string{"a"}}.In([]string{"y", "group:a"}))
	require.False(t, Subject{ID: "a"}.In([]string{"group:a"}))
}

func TestRBACBootstrapAdmins(t *testing.T) {
	r := RBAC{Source: fakeSource{dir: Directory{}}, OrgAdmins: []string{"admin"}}
	d, err := r.Authorize(t.Context(), Subject{ID: "admin"}, ActionResourceApply, Target{Kind: "Organization", Name: "acme"})
	require.NoError(t, err)
	require.True(t, d.Allowed)

	r.Source = fakeSource{err: errors.New("db down")}
	_, err = r.Authorize(t.Context(), Subject{ID: "admin"}, ActionResourceApply, Target{Kind: "Organization"})
	require.ErrorContains(t, err, "db down")

	d, err = AllowAll{}.Authorize(t.Context(), Anonymous, ActionRunStart, Target{})
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, "Workflow project/core/wf", Target{Kind: "Workflow", Scope: "project/core", Name: "wf"}.String())
}
