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
