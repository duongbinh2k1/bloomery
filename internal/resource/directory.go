package resource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Directory reads role bindings from the live Organization, Units and
// Projects (DESIGN §11.2). It implements authz.DirectorySource.
func (s *Service) Directory(ctx context.Context) (authz.Directory, error) {
	q := s.store.Queries()
	dir := authz.Directory{UnitAdmins: map[string][]string{}, Projects: map[string]authz.ProjectRoles{}}

	org, err := q.GetLiveOrganization(ctx)
	switch {
	case err == nil:
		spec, err := api.DecodeSpec[api.OrganizationSpec](toObject(org))
		if err != nil {
			return dir, fmt.Errorf("decode organization: %w", err)
		}
		dir.OrgAdmins = spec.Admins
	case !errors.Is(err, pgx.ErrNoRows):
		return dir, fmt.Errorf("load organization: %w", err)
	}

	units, err := s.listLive(ctx, api.KindUnit)
	if err != nil {
		return dir, err
	}
	for _, u := range units {
		spec, err := api.DecodeSpec[api.UnitSpec](u)
		if err != nil {
			return dir, fmt.Errorf("decode unit %s: %w", u.Metadata.Name, err)
		}
		scope, err := api.ParseScope(u.Metadata.Scope)
		if err != nil {
			return dir, err
		}
		dir.UnitAdmins[strings.Join(append(scope.UnitPath, u.Metadata.Name), "/")] = spec.Admins
	}

	projects, err := s.listLive(ctx, api.KindProject)
	if err != nil {
		return dir, err
	}
	for _, p := range projects {
		spec, err := api.DecodeSpec[api.ProjectSpec](p)
		if err != nil {
			return dir, fmt.Errorf("decode project %s: %w", p.Metadata.Name, err)
		}
		scope, err := api.ParseScope(p.Metadata.Scope)
		if err != nil {
			return dir, err
		}
		dir.Projects[p.Metadata.Name] = authz.ProjectRoles{UnitPath: scope.UnitPath, Owners: spec.Owners,
			Members: spec.Members, Viewers: spec.Viewers, JobRoles: spec.JobRoles}
	}
	return dir, nil
}

// Groups are the identity provider groups user is in now (ADR 0043). It
// implements authz.DirectorySource.
func (s *Service) Groups(ctx context.Context, user string) ([]string, error) {
	return groupsOf(ctx, s.store.Queries(), user, s.now())
}

// Blocked reports a user deactivated or deleted through SCIM (ADR 0048).
// It implements authz.DirectorySource.
func (s *Service) Blocked(ctx context.Context, user string) (bool, error) {
	b, err := s.store.Queries().SCIMUserBlocked(ctx, user)
	if err != nil {
		return false, fmt.Errorf("check whether %s is deactivated: %w", user, err)
	}
	return b, nil
}

// Subject is user with the groups they are in now.
func (s *Service) Subject(ctx context.Context, user string) (authz.Subject, error) {
	groups, err := s.Groups(ctx, user)
	return authz.Subject{ID: user, Groups: groups}, err
}

func groupsOf(ctx context.Context, q *db.Queries, user string, now time.Time) ([]string, error) {
	groups, err := q.ActiveUserGroups(ctx, db.ActiveUserGroupsParams{UserID: user, Now: pgtype.Timestamptz{Time: now, Valid: true}})
	if err != nil {
		return nil, fmt.Errorf("load groups of %s: %w", user, err)
	}
	return groups, nil
}

// listLive returns every live resource of kind, in all scopes.
func (s *Service) listLive(ctx context.Context, kind string) ([]api.Object, error) {
	var out []api.Object
	var after [3]string
	for {
		items, more, err := s.List(ctx, ListQuery{Kind: kind, After: after, PageSize: MaxPageSize})
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", kind, err)
		}
		for _, st := range items {
			out = append(out, st.Object)
		}
		if !more || len(items) == 0 {
			return out, nil
		}
		last := items[len(items)-1].Object
		after = [3]string{last.Kind, last.Metadata.Scope, last.Metadata.Name}
	}
}
