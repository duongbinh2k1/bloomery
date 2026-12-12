package authn

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Group memberships from the identity provider (ADR 0043).
const (
	// GroupSourceOIDC marks memberships seen in a sign-in's claims.
	GroupSourceOIDC = "oidc"
	// DefaultGroupsMaxAge is how long a membership seen at sign-in counts.
	DefaultGroupsMaxAge = 24 * time.Hour
	// MaxGroups bounds the memberships kept per user and source.
	MaxGroups = 500
	// EventGroupsSynced reports a change of a user's groups.
	EventGroupsSynced = "dev.bloomery.user.groups.synced"
)

// groupsClaim reads a groups claim: a list of strings or one string. It
// drops empty entries and duplicates and sorts the rest; ok is false when
// the claim is absent.
func groupsClaim(claims map[string]any, name string) (groups []string, ok bool, err error) {
	v, ok := claims[name]
	if !ok || v == nil {
		return nil, false, nil
	}
	switch v := v.(type) {
	case string:
		groups = []string{v}
	case []any:
		for _, e := range v {
			s, isStr := e.(string)
			if !isStr {
				return nil, true, fmt.Errorf("claim %s has a %T entry, want strings", name, e)
			}
			groups = append(groups, s)
		}
	default:
		return nil, true, fmt.Errorf("claim %s is a %T, want a list of strings", name, v)
	}
	groups = slices.DeleteFunc(groups, func(g string) bool { return strings.TrimSpace(g) == "" })
	slices.Sort(groups)
	return slices.Compact(groups), true, nil
}

// SyncGroups replaces user's memberships from source with groups, valid
// until expires, and audits the change. It returns how many groups were
// dropped over MaxGroups.
func (c *Credentials) SyncGroups(ctx context.Context, user, source string, groups []string, expires time.Time) (int, error) {
	dropped := 0
	if len(groups) > MaxGroups {
		dropped = len(groups) - MaxGroups
		groups = groups[:MaxGroups]
	}
	now := c.now()
	err := c.store.InTx(ctx, func(q *db.Queries) error {
		old, err := q.UserGroupsBySource(ctx, db.UserGroupsBySourceParams{UserID: user, Source: source})
		if err != nil {
			return fmt.Errorf("load groups: %w", err)
		}
		if err := q.DeleteUserGroupsBySource(ctx, db.DeleteUserGroupsBySourceParams{UserID: user, Source: source}); err != nil {
			return fmt.Errorf("delete groups: %w", err)
		}
		if len(groups) > 0 {
			if err := q.InsertUserGroups(ctx, db.InsertUserGroupsParams{UserID: user, Source: source, Groups: groups,
				SyncedAt: ts(now), ExpiresAt: ts(expires)}); err != nil {
				return fmt.Errorf("insert groups: %w", err)
			}
		}
		added, removed := diff(old, groups), diff(groups, old)
		if len(added) == 0 && len(removed) == 0 {
			return nil
		}
		return record(ctx, q, user, "user.groups.sync", "user/"+user, EventGroupsSynced,
			map[string]any{"user": user, "source": source, "added": added, "removed": removed}, now)
	})
	return dropped, err
}

// Groups are the groups user is in now, from every source.
func (c *Credentials) Groups(ctx context.Context, user string) ([]string, error) {
	groups, err := c.store.Queries().ActiveUserGroups(ctx, db.ActiveUserGroupsParams{UserID: user, Now: ts(c.now())})
	if err != nil {
		return nil, fmt.Errorf("load groups of %s: %w", user, err)
	}
	return groups, nil
}

// diff lists the sorted elements of b missing from sorted a.
func diff(a, b []string) []string {
	out := []string{}
	for _, s := range b {
		if _, found := slices.BinarySearch(a, s); !found {
			out = append(out, s)
		}
	}
	return out
}
