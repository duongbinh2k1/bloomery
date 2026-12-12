package scim

import (
	"context"
	"fmt"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

func toUser(r db.ScimUser) User {
	return User{ID: audit.UUIDString(r.ID), UserName: r.UserName, ExternalID: r.ExternalID.String,
		DisplayName: r.DisplayName.String, Active: r.Active, Created: r.CreatedAt.Time.UTC(), Modified: r.UpdatedAt.Time.UTC()}
}

// CreateUser provisions a user; a deactivated one is blocked at once.
func (s *Service) CreateUser(ctx context.Context, in UserInput) (User, error) {
	if err := in.normalize(); err != nil {
		return User{}, err
	}
	var out User
	err := s.tx(ctx, func(q *db.Queries, now time.Time) error {
		if err := userNameFree(ctx, q, in.UserName, [16]byte{}); err != nil {
			return err
		}
		row, err := q.InsertSCIMUser(ctx, db.InsertSCIMUserParams{UserName: in.UserName, ExternalID: text(in.ExternalID),
			DisplayName: text(in.DisplayName), Active: in.Active, Now: ts(now)})
		if err != nil {
			return fmt.Errorf("insert scim user: %w", err)
		}
		out = toUser(row)
		if err := s.settle(ctx, q, nil, row, now); err != nil {
			return err
		}
		return authn.Record(ctx, q, Actor, "scim.user.create", "user/"+row.UserName, EventUserCreated, userData(out), now)
	})
	return out, err
}

// GetUser reads a live user.
func (s *Service) GetUser(ctx context.Context, id string) (User, error) {
	uid, ok := parseID(id)
	if !ok {
		return User{}, notFound("User", id)
	}
	row, err := s.store.Queries().GetSCIMUser(ctx, uid)
	if isNoRows(err) {
		return User{}, notFound("User", id)
	}
	if err != nil {
		return User{}, fmt.Errorf("get scim user: %w", err)
	}
	return toUser(row), nil
}

// ListUsers lists live users matching f, from the 1-based start.
func (s *Service) ListUsers(ctx context.Context, f Filter, start, count int) ([]User, int, error) {
	q := s.store.Queries()
	name, ext := text(f["username"]), text(f["externalid"])
	total, err := q.CountSCIMUsers(ctx, db.CountSCIMUsersParams{UserName: name, ExternalID: ext})
	if err != nil {
		return nil, 0, fmt.Errorf("count scim users: %w", err)
	}
	rows, err := q.ListSCIMUsers(ctx, db.ListSCIMUsersParams{UserName: name, ExternalID: ext, MaxRows: int32(count), Skip: int32(start - 1)}) //nolint:gosec // bounded by the handler
	if err != nil {
		return nil, 0, fmt.Errorf("list scim users: %w", err)
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = toUser(r)
	}
	return out, int(total), nil
}

// ReplaceUser sets every kept attribute of a user (PUT).
func (s *Service) ReplaceUser(ctx context.Context, id string, in UserInput) (User, error) {
	return s.updateUser(ctx, id, func(UserInput) (UserInput, error) { return in, nil })
}

// PatchUser applies PATCH operations to a user.
func (s *Service) PatchUser(ctx context.Context, id string, ops []PatchOp) (User, error) {
	return s.updateUser(ctx, id, func(cur UserInput) (UserInput, error) { return patchUser(cur, ops) })
}

func (s *Service) updateUser(ctx context.Context, id string, change func(UserInput) (UserInput, error)) (User, error) {
	uid, ok := parseID(id)
	if !ok {
		return User{}, notFound("User", id)
	}
	var out User
	err := s.tx(ctx, func(q *db.Queries, now time.Time) error {
		old, err := q.GetSCIMUserForUpdate(ctx, uid)
		if isNoRows(err) {
			return notFound("User", id)
		}
		if err != nil {
			return fmt.Errorf("get scim user: %w", err)
		}
		in, err := change(UserInput{UserName: old.UserName, ExternalID: old.ExternalID.String, DisplayName: old.DisplayName.String, Active: old.Active})
		if err != nil {
			return err
		}
		if err := in.normalize(); err != nil {
			return err
		}
		if in.UserName != old.UserName {
			if err := userNameFree(ctx, q, in.UserName, uid.Bytes); err != nil {
				return err
			}
		}
		row, err := q.UpdateSCIMUser(ctx, db.UpdateSCIMUserParams{UserName: in.UserName, ExternalID: text(in.ExternalID),
			DisplayName: text(in.DisplayName), Active: in.Active, Now: ts(now), ID: uid})
		if err != nil {
			return fmt.Errorf("update scim user: %w", err)
		}
		out = toUser(row)
		if err := s.settle(ctx, q, &old, row, now); err != nil {
			return err
		}
		event, action := EventUserUpdated, "scim.user.update"
		if old.Active && !row.Active {
			event, action = EventUserDeactivated, "scim.user.deactivate"
		}
		return authn.Record(ctx, q, Actor, action, "user/"+row.UserName, event, userData(out), now)
	})
	return out, err
}

// DeleteUser removes a user from SCIM, revoking everything they hold. A
// tombstone keeps them blocked.
func (s *Service) DeleteUser(ctx context.Context, id string) error {
	uid, ok := parseID(id)
	if !ok {
		return notFound("User", id)
	}
	return s.tx(ctx, func(q *db.Queries, now time.Time) error {
		row, err := q.GetSCIMUserForUpdate(ctx, uid)
		if isNoRows(err) {
			return notFound("User", id)
		}
		if err != nil {
			return fmt.Errorf("get scim user: %w", err)
		}
		if err := q.RemoveSCIMUserMemberships(ctx, uid); err != nil {
			return fmt.Errorf("remove memberships: %w", err)
		}
		if err := q.DeleteSCIMUser(ctx, db.DeleteSCIMUserParams{Now: ts(now), ID: uid}); err != nil {
			return fmt.Errorf("delete scim user: %w", err)
		}
		if err := authn.RevokeUser(ctx, q, Actor, row.UserName, "deleted by the identity provider", now); err != nil {
			return err
		}
		return authn.Record(ctx, q, Actor, "scim.user.delete", "user/"+row.UserName, EventUserDeleted, userData(toUser(row)), now)
	})
}

// settle brings a user's credentials and memberships in line after a
// change from old (nil when created) to row: a renamed user's old id and a
// deactivated user lose everything; an active one has exactly its SCIM
// groups.
func (s *Service) settle(ctx context.Context, q *db.Queries, old *db.ScimUser, row db.ScimUser, now time.Time) error {
	if old != nil && old.UserName != row.UserName {
		if err := authn.RevokeUser(ctx, q, Actor, old.UserName, "renamed to "+row.UserName+" by the identity provider", now); err != nil {
			return err
		}
	}
	if !row.Active {
		if old != nil && !old.Active && old.UserName == row.UserName {
			return nil // still inactive: nothing left to revoke
		}
		return authn.RevokeUser(ctx, q, Actor, row.UserName, "deactivated by the identity provider", now)
	}
	return syncUser(ctx, q, row, now)
}

// syncUser writes an active user's SCIM groups as memberships.
func syncUser(ctx context.Context, q *db.Queries, u db.ScimUser, now time.Time) error {
	names, err := q.SCIMGroupNamesOfUser(ctx, u.ID)
	if err != nil {
		return fmt.Errorf("load groups of %s: %w", u.UserName, err)
	}
	_, err = authn.ReplaceGroups(ctx, q, Actor, u.UserName, GroupSource, names, nil, now)
	return err
}

// userNameFree refuses a userName another live user has, ignoring case.
func userNameFree(ctx context.Context, q *db.Queries, name string, self [16]byte) error {
	id := self
	taken, err := q.SCIMUserNameTaken(ctx, db.SCIMUserNameTakenParams{UserName: name, ID: uuidOf(id)})
	if err != nil {
		return fmt.Errorf("check userName: %w", err)
	}
	if taken {
		return errorf(409, "uniqueness", "userName %q is already provisioned", name)
	}
	return nil
}

func userData(u User) map[string]any {
	return map[string]any{"id": u.ID, "userName": u.UserName, "externalId": u.ExternalID, "active": u.Active}
}
