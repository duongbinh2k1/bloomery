package scim

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

func (s *Service) loadGroup(ctx context.Context, q *db.Queries, r db.ScimGroup, members bool) (Group, error) {
	g := Group{ID: audit.UUIDString(r.ID), DisplayName: r.DisplayName, ExternalID: r.ExternalID.String,
		Created: r.CreatedAt.Time.UTC(), Modified: r.UpdatedAt.Time.UTC()}
	if !members {
		return g, nil
	}
	rows, err := q.SCIMGroupMembers(ctx, r.ID)
	if err != nil {
		return Group{}, fmt.Errorf("list members: %w", err)
	}
	g.Members = make([]Member, len(rows))
	for i, m := range rows {
		g.Members[i] = Member{ID: audit.UUIDString(m.ID), UserName: m.UserName}
	}
	return g, nil
}

// CreateGroup provisions a group with its members.
func (s *Service) CreateGroup(ctx context.Context, in GroupInput) (Group, error) {
	if err := in.normalize(); err != nil {
		return Group{}, err
	}
	var out Group
	err := s.tx(ctx, func(q *db.Queries, now time.Time) error {
		if err := groupNameFree(ctx, q, in.DisplayName, pgtype.UUID{}); err != nil {
			return err
		}
		members, err := liveUsers(ctx, q, in.Members)
		if err != nil {
			return err
		}
		row, err := q.InsertSCIMGroup(ctx, db.InsertSCIMGroupParams{DisplayName: in.DisplayName, ExternalID: text(in.ExternalID), Now: ts(now)})
		if err != nil {
			return fmt.Errorf("insert scim group: %w", err)
		}
		if err := q.AddSCIMGroupMembers(ctx, db.AddSCIMGroupMembersParams{GroupID: row.ID, UserIds: members}); err != nil {
			return fmt.Errorf("add members: %w", err)
		}
		if err := resync(ctx, q, members, now); err != nil {
			return err
		}
		if out, err = s.loadGroup(ctx, q, row, true); err != nil {
			return err
		}
		return authn.Record(ctx, q, Actor, "scim.group.create", "group/"+row.DisplayName, EventGroupCreated, groupData(out), now)
	})
	return out, err
}

// GetGroup reads a group, with its members unless leaving them out.
func (s *Service) GetGroup(ctx context.Context, id string, members bool) (Group, error) {
	gid, ok := parseID(id)
	if !ok {
		return Group{}, notFound("Group", id)
	}
	q := s.store.Queries()
	row, err := q.GetSCIMGroup(ctx, gid)
	if isNoRows(err) {
		return Group{}, notFound("Group", id)
	}
	if err != nil {
		return Group{}, fmt.Errorf("get scim group: %w", err)
	}
	return s.loadGroup(ctx, q, row, members)
}

// ListGroups lists groups matching f, from the 1-based start.
func (s *Service) ListGroups(ctx context.Context, f Filter, start, count int, members bool) ([]Group, int, error) {
	q := s.store.Queries()
	name, ext := text(f["displayname"]), text(f["externalid"])
	total, err := q.CountSCIMGroups(ctx, db.CountSCIMGroupsParams{DisplayName: name, ExternalID: ext})
	if err != nil {
		return nil, 0, fmt.Errorf("count scim groups: %w", err)
	}
	rows, err := q.ListSCIMGroups(ctx, db.ListSCIMGroupsParams{DisplayName: name, ExternalID: ext, MaxRows: int32(count), Skip: int32(start - 1)}) //nolint:gosec // bounded by the handler
	if err != nil {
		return nil, 0, fmt.Errorf("list scim groups: %w", err)
	}
	out := make([]Group, 0, len(rows))
	for _, r := range rows {
		g, err := s.loadGroup(ctx, q, r, members)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, g)
	}
	return out, int(total), nil
}

// ReplaceGroup sets a group's name and its whole member list (PUT).
func (s *Service) ReplaceGroup(ctx context.Context, id string, in GroupInput) (Group, error) {
	return s.updateGroup(ctx, id, func(cur groupState) (groupState, error) {
		return groupState{GroupInput: in, set: true}, nil
	})
}

// PatchGroup applies PATCH operations to a group.
func (s *Service) PatchGroup(ctx context.Context, id string, ops []PatchOp) (Group, error) {
	return s.updateGroup(ctx, id, func(cur groupState) (groupState, error) { return patchGroup(cur, ops) })
}

// groupState is a group being changed: its attributes and, when set, its
// full member list; otherwise add and remove change the current one.
type groupState struct {
	GroupInput
	set         bool
	add, remove []string
}

func (s *Service) updateGroup(ctx context.Context, id string, change func(groupState) (groupState, error)) (Group, error) {
	gid, ok := parseID(id)
	if !ok {
		return Group{}, notFound("Group", id)
	}
	var out Group
	err := s.tx(ctx, func(q *db.Queries, now time.Time) error {
		old, err := q.GetSCIMGroupForUpdate(ctx, gid)
		if isNoRows(err) {
			return notFound("Group", id)
		}
		if err != nil {
			return fmt.Errorf("get scim group: %w", err)
		}
		next, err := change(groupState{GroupInput: GroupInput{DisplayName: old.DisplayName, ExternalID: old.ExternalID.String}})
		if err != nil {
			return err
		}
		if err := next.normalize(); err != nil {
			return err
		}
		if len(next.add)+len(next.remove) > MaxMembers {
			return errorf(400, "invalidValue", "at most %d members per request", MaxMembers)
		}
		if next.DisplayName != old.DisplayName {
			if err := groupNameFree(ctx, q, next.DisplayName, gid); err != nil {
				return err
			}
		}
		before, err := memberIDs(ctx, q, gid)
		if err != nil {
			return err
		}
		if err := applyMembers(ctx, q, gid, before, next); err != nil {
			return err
		}
		row, err := q.UpdateSCIMGroup(ctx, db.UpdateSCIMGroupParams{DisplayName: next.DisplayName, ExternalID: text(next.ExternalID), Now: ts(now), ID: gid})
		if err != nil {
			return fmt.Errorf("update scim group: %w", err)
		}
		after, err := memberIDs(ctx, q, gid)
		if err != nil {
			return err
		}
		affected := symmetricDiff(before, after)
		if row.DisplayName != old.DisplayName {
			affected = union(before, after) // every member's group name changed
		}
		if err := resync(ctx, q, affected, now); err != nil {
			return err
		}
		if out, err = s.loadGroup(ctx, q, row, true); err != nil {
			return err
		}
		return authn.Record(ctx, q, Actor, "scim.group.update", "group/"+row.DisplayName, EventGroupUpdated, groupData(out), now)
	})
	return out, err
}

// applyMembers writes a group's new member list, or its additions and
// removals.
func applyMembers(ctx context.Context, q *db.Queries, gid pgtype.UUID, before []pgtype.UUID, next groupState) error {
	if next.set {
		want, err := liveUsers(ctx, q, next.Members)
		if err != nil {
			return err
		}
		if err := q.RemoveSCIMGroupMembers(ctx, db.RemoveSCIMGroupMembersParams{GroupID: gid, UserIds: minus(before, want)}); err != nil {
			return fmt.Errorf("remove members: %w", err)
		}
		if err := q.AddSCIMGroupMembers(ctx, db.AddSCIMGroupMembersParams{GroupID: gid, UserIds: want}); err != nil {
			return fmt.Errorf("add members: %w", err)
		}
		return nil
	}
	add, err := liveUsers(ctx, q, next.add)
	if err != nil {
		return err
	}
	var remove []pgtype.UUID
	for _, id := range next.remove {
		if u, ok := parseID(id); ok { // an unknown member is not a member: nothing to remove
			remove = append(remove, u)
		}
	}
	if err := q.RemoveSCIMGroupMembers(ctx, db.RemoveSCIMGroupMembersParams{GroupID: gid, UserIds: remove}); err != nil {
		return fmt.Errorf("remove members: %w", err)
	}
	if err := q.AddSCIMGroupMembers(ctx, db.AddSCIMGroupMembersParams{GroupID: gid, UserIds: add}); err != nil {
		return fmt.Errorf("add members: %w", err)
	}
	return nil
}

// DeleteGroup removes a group; its members lose it.
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	gid, ok := parseID(id)
	if !ok {
		return notFound("Group", id)
	}
	return s.tx(ctx, func(q *db.Queries, now time.Time) error {
		row, err := q.GetSCIMGroupForUpdate(ctx, gid)
		if isNoRows(err) {
			return notFound("Group", id)
		}
		if err != nil {
			return fmt.Errorf("get scim group: %w", err)
		}
		members, err := memberIDs(ctx, q, gid)
		if err != nil {
			return err
		}
		if err := q.DeleteSCIMGroup(ctx, gid); err != nil {
			return fmt.Errorf("delete scim group: %w", err)
		}
		if err := resync(ctx, q, members, now); err != nil {
			return err
		}
		return authn.Record(ctx, q, Actor, "scim.group.delete", "group/"+row.DisplayName, EventGroupDeleted,
			map[string]any{"id": audit.UUIDString(row.ID), "displayName": row.DisplayName}, now)
	})
}

// liveUsers parses member ids and requires each to be a live user.
func liveUsers(ctx context.Context, q *db.Queries, ids []string) ([]pgtype.UUID, error) {
	want := make([]pgtype.UUID, 0, len(ids))
	for _, s := range ids {
		u, ok := parseID(s)
		if !ok {
			return nil, errorf(400, "invalidValue", "member %q is not a user id", s)
		}
		if !slices.Contains(want, u) {
			want = append(want, u)
		}
	}
	if len(want) == 0 {
		return want, nil
	}
	live, err := q.LiveSCIMUserIDs(ctx, want)
	if err != nil {
		return nil, fmt.Errorf("check members: %w", err)
	}
	for _, u := range want {
		if !slices.Contains(live, u) {
			return nil, errorf(400, "invalidValue", "member %s is not a provisioned user", audit.UUIDString(u))
		}
	}
	return want, nil
}

func memberIDs(ctx context.Context, q *db.Queries, gid pgtype.UUID) ([]pgtype.UUID, error) {
	rows, err := q.SCIMGroupMembers(ctx, gid)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	out := make([]pgtype.UUID, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out, nil
}

// resync rewrites the memberships of the active users among ids; inactive
// ones hold none.
func resync(ctx context.Context, q *db.Queries, ids []pgtype.UUID, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	users, err := q.ActiveSCIMUsers(ctx, ids)
	if err != nil {
		return fmt.Errorf("load members: %w", err)
	}
	for _, u := range users {
		if err := syncUser(ctx, q, u, now); err != nil {
			return err
		}
	}
	return nil
}

func groupNameFree(ctx context.Context, q *db.Queries, name string, self pgtype.UUID) error {
	if !self.Valid {
		self = uuidOf([16]byte{})
	}
	taken, err := q.SCIMGroupNameTaken(ctx, db.SCIMGroupNameTakenParams{DisplayName: name, ID: self})
	if err != nil {
		return fmt.Errorf("check displayName: %w", err)
	}
	if taken {
		return errorf(409, "uniqueness", "group %q already exists", name)
	}
	return nil
}

func minus(a, b []pgtype.UUID) []pgtype.UUID {
	var out []pgtype.UUID
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func union(a, b []pgtype.UUID) []pgtype.UUID { return append(slices.Clone(a), minus(b, a)...) }

func symmetricDiff(a, b []pgtype.UUID) []pgtype.UUID { return append(minus(a, b), minus(b, a)...) }

func uuidOf(b [16]byte) pgtype.UUID { return pgtype.UUID{Bytes: b, Valid: true} }

func groupData(g Group) map[string]any {
	members := make([]string, len(g.Members))
	for i, m := range g.Members {
		members[i] = m.UserName
	}
	return map[string]any{"id": g.ID, "displayName": g.DisplayName, "members": members}
}
