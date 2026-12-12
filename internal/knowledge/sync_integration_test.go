//go:build integration

package knowledge

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// flaky fails every sync until ok is set, then serves one document.
type flaky struct {
	calls atomic.Int32
	ok    atomic.Bool
}

func (f *flaky) Info() pk.Info                { return pk.Info{Name: "flaky"} }
func (f *flaky) Validate(plugin.Config) error { return nil }
func (f *flaky) Sync(context.Context, plugin.Config, string) (pk.Changes, error) {
	f.calls.Add(1)
	if !f.ok.Load() {
		return pk.Changes{}, errors.New("upstream down")
	}
	return pk.Changes{Complete: true, Cursor: "c1", Documents: []pk.Document{{ID: "a.md", Version: "v1", Title: "A", Text: "alpha beta"}}}, nil
}

// A failed sync backs off, also for a spec generation not synced yet.
func TestFailedSyncBacksOff(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	conn := &flaky{}
	connectors := Connectors{"up": conn}
	res := resource.NewService(st, resource.Options{Hooks: []resource.AdmissionHook{connectors}})
	for _, raw := range []map[string]any{
		{"kind": api.KindOrganization, "metadata": map[string]any{"name": "acme"}, "spec": map[string]any{"admins": []any{"admin"}}},
		{"kind": api.KindKnowledgeSource, "metadata": map[string]any{"name": "docs", "scope": "org"}, "spec": map[string]any{"connector": "up"}},
	} {
		raw["apiVersion"] = api.APIVersion
		obj, err := api.Parse(raw)
		require.NoError(t, err)
		_, err = res.Apply(ctx, "admin", obj, false)
		require.NoError(t, err)
	}
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	svc := New(st, res, nil, connectors, slog.New(slog.DiscardHandler), func() time.Time { return now })

	found, err := svc.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)
	found, err = svc.Step(ctx)
	require.NoError(t, err)
	require.False(t, found, "the failure waits out its backoff")
	require.EqualValues(t, 1, conn.calls.Load())

	conn.ok.Store(true)
	now = now.Add(time.Minute)
	found, err = svc.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)
	rows, err := st.Queries().ListKnowledgeDocumentVersions(ctx, mustSourceID(t, res))
	require.NoError(t, err)
	require.Len(t, rows, 1, "the retry reads everything")
}

func mustSourceID(t *testing.T, res *resource.Service) pgtype.UUID {
	t.Helper()
	s, err := res.Get(t.Context(), api.KindKnowledgeSource, "org", "docs")
	require.NoError(t, err)
	var id pgtype.UUID
	require.NoError(t, id.Scan(s.ID))
	return id
}

// handbook serves one Markdown document in two sections.
type handbook struct{}

func (handbook) Info() pk.Info                { return pk.Info{Name: "handbook"} }
func (handbook) Validate(plugin.Config) error { return nil }
func (handbook) Sync(context.Context, plugin.Config, string) (pk.Changes, error) {
	return pk.Changes{Complete: true, Cursor: "c1", Documents: []pk.Document{{ID: "pay.md", Version: "v1", Title: "Payments",
		Text: "# Payments\n\n## Retries\n\nRetry captures twice.\n\n## Refunds\n\nRefund within a day.\n"}}}, nil
}

// On-demand reads (ADR 0026 step C): knowledge.requirePinned refuses
// them, from the project's policy or the task's; Document returns a
// readable document's chunks in order.
func TestOnDemandReads(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	connectors := Connectors{"docs": handbook{}}
	rbac := &authz.RBAC{OrgAdmins: []string{"admin"}}
	res := resource.NewService(st, resource.Options{Authorizer: rbac, Hooks: []resource.AdmissionHook{connectors}})
	rbac.Source = res
	for _, raw := range []map[string]any{
		{"kind": api.KindOrganization, "metadata": map[string]any{"name": "acme"}, "spec": map[string]any{"admins": []any{"admin"}}},
		{"kind": api.KindUnit, "metadata": map[string]any{"name": "dev", "scope": "org"}, "spec": map[string]any{}},
		{"kind": api.KindProject, "metadata": map[string]any{"name": "open", "scope": "unit/dev"},
			"spec": map[string]any{"repo": map[string]any{"provider": "local", "url": "file:///x"}, "members": []any{"alice"}}},
		{"kind": api.KindProject, "metadata": map[string]any{"name": "strict", "scope": "unit/dev"},
			"spec": map[string]any{"repo": map[string]any{"provider": "local", "url": "file:///x"}, "members": []any{"alice"}}},
		{"kind": api.KindPolicy, "metadata": map[string]any{"name": "pinned", "scope": "project/strict"},
			"spec": map[string]any{"mandatory": map[string]any{"knowledge": map[string]any{"requirePinned": true}}}},
		{"kind": api.KindKnowledgeSource, "metadata": map[string]any{"name": "handbook", "scope": "org"}, "spec": map[string]any{"connector": "docs"}},
	} {
		raw["apiVersion"] = api.APIVersion
		obj, err := api.Parse(raw)
		require.NoError(t, err)
		_, err = res.Apply(ctx, "admin", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	svc := New(st, res, rbac, connectors, slog.New(slog.DiscardHandler), nil)
	found, err := svc.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)

	_, err = svc.Search(ctx, "alice", Query{Project: "open", Text: "refund", OnDemand: true})
	require.NoError(t, err)
	_, err = svc.Search(ctx, "alice", Query{Project: "strict", Text: "refund", OnDemand: true})
	require.ErrorContains(t, err, "knowledge.requirePinned forbids searching knowledge on demand")
	ps, err := svc.Search(ctx, "alice", Query{Project: "strict", Text: "refund"})
	require.NoError(t, err, "pinned queries are still allowed")
	require.NotEmpty(t, ps)
	_, err = svc.Search(ctx, "alice", Query{Project: "open", Text: "refund", OnDemand: true,
		TaskPolicy: map[string]any{"knowledge.requirePinned": true}})
	require.ErrorContains(t, err, "requirePinned", "the task's frozen policy counts too")

	doc, truncated, err := svc.Document(ctx, "alice", DocumentQuery{Project: "open", Source: "handbook", DocID: "pay.md"})
	require.NoError(t, err)
	require.False(t, truncated)
	require.Len(t, doc, 2)
	require.Equal(t, "Payments › Retries", doc[0].Heading)
	require.Equal(t, "Payments › Refunds", doc[1].Heading)
	_, _, err = svc.Document(ctx, "alice", DocumentQuery{Project: "open", Source: "handbook", DocID: "nope.md"})
	require.ErrorIs(t, err, resource.ErrNotFound)
	_, _, err = svc.Document(ctx, "alice", DocumentQuery{Project: "open", Source: "hr", DocID: "pay.md"})
	require.ErrorContains(t, err, `may not read knowledge source "hr"`)
	_, _, err = svc.Document(ctx, "alice", DocumentQuery{Project: "strict", Source: "handbook", DocID: "pay.md"})
	require.ErrorContains(t, err, "requirePinned")
	_, _, err = svc.Document(ctx, "bob", DocumentQuery{Project: "open", Source: "handbook", DocID: "pay.md"})
	require.ErrorContains(t, err, "bob may not read knowledge for open")
}
