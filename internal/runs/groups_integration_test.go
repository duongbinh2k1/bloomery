//go:build integration

package runs

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ADR 0043: a job role held through group:<name> lets the group's members
// approve, list the decision in their inbox, and be mentioned in chat,
// while the membership has not expired.
func TestJobRoleHeldThroughGroup(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	q := f.st.Queries()
	obj, err := api.Parse(map[string]any{"apiVersion": api.APIVersion, "kind": api.KindProject,
		"metadata": map[string]any{"name": "p", "scope": "unit/dev"},
		"spec": map[string]any{"repo": map[string]any{"provider": "local", "url": "./x"}, "owners": []any{"owner"},
			"members": []any{"mia"}, "jobRoles": map[string]any{"Lead": []any{"lea", "group:leads"}, "Dev": []any{"dan"}},
			"packs": []any{map[string]any{"name": "review-pack", "version": "^1.0.0", "roleMapping": map[string]any{"Reviewer": "Lead"}}}}})
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.NoError(t, err)
	join := func(user string, expires time.Time) {
		t.Helper()
		require.NoError(t, q.InsertUserGroups(ctx, db.InsertUserGroupsParams{UserID: user, Source: "oidc", Groups: []string{"leads"},
			SyncedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}, ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true}}))
	}
	join("gil", time.Now().Add(time.Hour))
	join("old", time.Now().Add(-time.Minute))

	v, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	sid := v.State.Run.ID

	items, err := f.svc.ListInbox(ctx, "gil", "")
	require.NoError(t, err)
	require.Len(t, items, 1, "gil is a Lead through group:leads")
	_, err = f.svc.Approve(ctx, "old", sid, "review", "")
	require.Equal(t, resource.ReasonForbidden, code(err), "an expired membership holds no role")
	_, err = f.svc.Approve(ctx, "gil", sid, "review", "ok")
	require.NoError(t, err)

	members, err := roleMembers(ctx, q, []string{"lea", "group:leads", "group:nobody", "gil"}, time.Now())
	require.NoError(t, err)
	require.Equal(t, []string{"gil", "lea"}, members, "chat mentions reach group members once")
}
