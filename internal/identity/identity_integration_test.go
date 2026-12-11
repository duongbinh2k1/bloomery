//go:build integration

package identity

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// adminIs allows identity.admin to one user.
type adminIs string

func (a adminIs) Authorize(_ context.Context, sub authz.Subject, _ authz.Action, _ authz.Target) (authz.Decision, error) {
	if sub.ID == string(a) {
		return authz.Decision{Allowed: true, Reason: "org-admin"}, nil
	}
	return authz.Decision{Reason: "needs org-admin"}, nil
}

type env struct {
	svc   *Service
	st    *store.Store
	clock *time.Time
}

func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	org, err := api.Parse(map[string]any{"apiVersion": "bloomery.dev/v1alpha1", "kind": "Organization",
		"metadata": map[string]any{"name": "acme"}, "spec": map[string]any{"admins": []any{"root"}}})
	require.NoError(t, err)
	_, err = resource.NewService(st, resource.Options{}).Apply(ctx, "root", org, false)
	require.NoError(t, err)
	clock := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	svc := New(st, adminIs("root"))
	svc.now = func() time.Time { return clock }
	return env{svc: svc, st: st, clock: &clock}
}

func (e env) audit(t *testing.T) []string {
	t.Helper()
	q := e.st.Queries()
	org, err := q.GetLiveOrganization(t.Context())
	require.NoError(t, err)
	rows, err := q.ListAudit(t.Context(), db.ListAuditParams{OrgID: org.ID, Limit: 1000})
	require.NoError(t, err)
	var out []string
	for _, r := range rows {
		out = append(out, r.Action+" "+r.Actor+" "+r.Target)
	}
	return out
}

func TestLinkNeedsTheNamedLogin(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	code, err := e.svc.CreateCode(ctx, "alice", "github", "@Octocat")
	require.NoError(t, err)
	require.Equal(t, "octocat", code.Login, "logins are case-insensitive")
	require.Equal(t, "/bloomery link "+code.Code, code.Command())

	_, err = e.svc.Redeem(ctx, "github", "mallory", code.Code)
	require.ErrorIs(t, err, ErrBadCode, "a copied code is useless to another login")
	_, err = e.svc.Redeem(ctx, "gitlab", "octocat", code.Code)
	require.ErrorIs(t, err, ErrBadCode, "a code is for one provider")

	link, err := e.svc.Redeem(ctx, "github", "OctoCat", " "+code.Code+" ")
	require.NoError(t, err, "the wrong login did not use the code up")
	require.Equal(t, Link{Provider: "github", Login: "octocat", User: "alice", LinkedAt: *e.clock}, link)
	_, err = e.svc.Redeem(ctx, "github", "octocat", code.Code)
	require.ErrorIs(t, err, ErrBadCode, "single use")

	user, err := e.svc.UserFor(ctx, "github", "OCTOCAT")
	require.NoError(t, err)
	require.Equal(t, "alice", user)
	_, err = e.svc.UserFor(ctx, "github", "mallory")
	require.ErrorIs(t, err, ErrNotFound)
	require.Contains(t, e.audit(t), "identity.link alice identity/github/octocat")
}

func TestCodesExpireAndReplaceEachOther(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	first, err := e.svc.CreateCode(ctx, "alice", "github", "octocat")
	require.NoError(t, err)
	second, err := e.svc.CreateCode(ctx, "alice", "github", "octocat")
	require.NoError(t, err)
	_, err = e.svc.Redeem(ctx, "github", "octocat", first.Code)
	require.ErrorIs(t, err, ErrBadCode, "a new code replaces the previous one")

	*e.clock = e.clock.Add(CodeTTL + time.Second)
	_, err = e.svc.Redeem(ctx, "github", "octocat", second.Code)
	require.ErrorIs(t, err, ErrBadCode, "expired")

	for _, bad := range [][2]string{{"GitHub", "x"}, {"github", "-x"}, {"github", "a b"}, {"", "x"}} {
		_, err := e.svc.CreateCode(ctx, "alice", bad[0], bad[1])
		require.ErrorIs(t, err, ErrInvalid, bad)
	}
}

func TestRelinkMovesTheLogin(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	link := func(user, login string) {
		c, err := e.svc.CreateCode(ctx, user, "github", login)
		require.NoError(t, err)
		_, err = e.svc.Redeem(ctx, "github", login, c.Code)
		require.NoError(t, err)
	}
	link("alice", "octocat")
	link("alice", "octo-two") // one login per user and provider
	_, err := e.svc.UserFor(ctx, "github", "octocat")
	require.ErrorIs(t, err, ErrNotFound)
	link("bob", "octo-two") // the login's owner moved it to another account
	user, err := e.svc.UserFor(ctx, "github", "octo-two")
	require.NoError(t, err)
	require.Equal(t, "bob", user)
	mine, err := e.svc.List(ctx, "alice", false)
	require.NoError(t, err)
	require.Empty(t, mine)
}

func TestUnlinkAndList(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	for user, login := range map[string]string{"alice": "octocat", "bob": "bobby"} {
		c, err := e.svc.CreateCode(ctx, user, "github", login)
		require.NoError(t, err)
		_, err = e.svc.Redeem(ctx, "github", login, c.Code)
		require.NoError(t, err)
	}
	_, err := e.svc.List(ctx, "alice", true)
	require.ErrorIs(t, err, ErrForbidden)
	all, err := e.svc.List(ctx, "root", true)
	require.NoError(t, err)
	require.Len(t, all, 2)

	_, err = e.svc.Unlink(ctx, "alice", "github", "bob")
	require.ErrorIs(t, err, ErrForbidden, "only an org-admin removes someone else's link")
	_, err = e.svc.Unlink(ctx, "alice", "github", "")
	require.NoError(t, err)
	_, err = e.svc.Unlink(ctx, "alice", "github", "")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.Unlink(ctx, "root", "github", "bob")
	require.NoError(t, err)
	require.Contains(t, e.audit(t), "identity.unlink root identity/github/bobby")
}
