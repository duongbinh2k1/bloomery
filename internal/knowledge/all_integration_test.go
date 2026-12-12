//go:build integration

package knowledge

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// shelf serves whatever documents it holds.
type shelf struct {
	mu   sync.Mutex
	docs []pk.Document
}

func (s *shelf) Info() pk.Info                { return pk.Info{Name: "shelf"} }
func (s *shelf) Validate(plugin.Config) error { return nil }
func (s *shelf) Sync(context.Context, plugin.Config, string) (pk.Changes, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pk.Changes{Complete: true, Cursor: "c", Documents: append([]pk.Document(nil), s.docs...)}, nil
}

func (s *shelf) put(d pk.Document) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docs = append(s.docs, d)
}

// ADR 0052: an all query returns whole documents, source by source in the
// order asked, newest first, within its byte limit; a document that does
// not fit is counted, and a smaller older one may still fit.
func TestAllQuery(t *testing.T) {
	ctx := t.Context()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	books, notes := &shelf{}, &shelf{}
	connectors := Connectors{"books": books, "notes": notes}
	rbac := &authz.RBAC{OrgAdmins: []string{"admin"}}
	res := resource.NewService(st, resource.Options{Authorizer: rbac, Hooks: []resource.AdmissionHook{connectors}})
	rbac.Source = res
	for _, raw := range []map[string]any{
		{"kind": api.KindOrganization, "metadata": map[string]any{"name": "acme"}, "spec": map[string]any{"admins": []any{"admin"}}},
		{"kind": api.KindUnit, "metadata": map[string]any{"name": "dev", "scope": "org"}, "spec": map[string]any{}},
		{"kind": api.KindProject, "metadata": map[string]any{"name": "code", "scope": "unit/dev"},
			"spec": map[string]any{"repo": map[string]any{"provider": "local", "url": "file:///x"}, "members": []any{"alice"}}},
		{"kind": api.KindKnowledgeSource, "metadata": map[string]any{"name": "books", "scope": "org"}, "spec": map[string]any{"connector": "books"}},
		{"kind": api.KindKnowledgeSource, "metadata": map[string]any{"name": "notes", "scope": "project/code"}, "spec": map[string]any{"connector": "notes"}},
		{"kind": api.KindKnowledgeSource, "metadata": map[string]any{"name": "secret", "scope": "org"},
			"spec": map[string]any{"connector": "notes", "classification": "restricted"}},
		{"kind": api.KindPolicy, "metadata": map[string]any{"name": "class", "scope": "project/code"},
			"spec": map[string]any{"mandatory": map[string]any{"knowledge": map[string]any{"maxClassification": "internal"}}}},
	} {
		raw["apiVersion"] = api.APIVersion
		obj, err := api.Parse(raw)
		require.NoError(t, err)
		_, err = res.Apply(ctx, "admin", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	svc := New(st, res, rbac, connectors, slog.New(slog.DiscardHandler), func() time.Time { return now })
	syncAll := func() {
		for {
			found, err := svc.Step(ctx)
			require.NoError(t, err)
			if !found {
				return
			}
		}
	}
	books.put(pk.Document{ID: "old", Version: "1", Title: "Old", Text: "old book"})
	books.put(pk.Document{ID: "big", Version: "1", Title: "Big", Text: strings.Repeat("x", 300)})
	notes.put(pk.Document{ID: "n1", Version: "1", Title: "Note", Text: "# Note\n\n## A\n\none\n\n## B\n\ntwo\n"})
	syncAll()
	now = now.Add(time.Hour)
	books.put(pk.Document{ID: "zz-new", Version: "1", Title: "New", Text: "new book"})
	require.NoError(t, svc.RequestSync(ctx, "admin", "org", "books"))
	syncAll()

	got, err := svc.All(ctx, "alice", AllQuery{Project: "code", Sources: []string{"notes", "books"}, MaxBytes: 100})
	require.NoError(t, err)
	var docs []string
	for _, p := range got.Passages {
		docs = append(docs, p.Source+"/"+p.DocID+":"+p.Heading)
	}
	require.Equal(t, []string{"notes/n1:Note › A", "notes/n1:Note › B", "books/zz-new:New", "books/old:Old"}, docs,
		"sources in the order asked, a document's chunks in order, newest document first")
	require.Equal(t, 1, got.Omitted, "the 300-byte document does not fit; the older small one still does")
	require.NotEmpty(t, got.Passages[0].Digest)

	got, err = svc.All(ctx, "alice", AllQuery{Project: "code", Sources: []string{"books"}, MaxBytes: 10})
	require.NoError(t, err)
	require.Len(t, got.Passages, 1)
	require.Equal(t, "zz-new", got.Passages[0].DocID)
	require.Equal(t, 2, got.Omitted, "what is left after the first document is too little for the others")

	got, err = svc.All(ctx, "alice", AllQuery{Project: "code", Sources: []string{"books"}})
	require.NoError(t, err)
	require.Len(t, got.Passages, 3, "everything fits in the default limit")
	require.Zero(t, got.Omitted)

	_, err = svc.All(ctx, "alice", AllQuery{Project: "code", Sources: []string{"secret"}})
	require.ErrorContains(t, err, `may not read knowledge source "secret"`, "policy still applies")
	_, err = svc.All(ctx, "alice", AllQuery{Project: "code", Sources: []string{"books"},
		TaskPolicy: map[string]any{"knowledge.allowedSources": []any{"notes"}}})
	require.ErrorContains(t, err, `may not read knowledge source "books"`, "and the task's frozen policy")
	_, err = svc.All(ctx, "bob", AllQuery{Project: "code", Sources: []string{"books"}})
	require.ErrorContains(t, err, "bob may not read knowledge for code")
	_, err = svc.All(ctx, "alice", AllQuery{Project: "code"})
	require.ErrorContains(t, err, "names its sources")
}
