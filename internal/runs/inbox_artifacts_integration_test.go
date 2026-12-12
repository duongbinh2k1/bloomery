//go:build integration

package runs

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// An Inbox item lists what the decision is about: the newest artifact at
// each node and path of the run, newest first, at most MaxInboxArtifacts.
func TestInboxListsArtifacts(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "lou", v.State.Run.ID)
	require.NoError(t, err)
	build, review := mustUUID(v.State.Nodes[0].ID), mustUUID(v.State.Nodes[1].ID)
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	add := func(node pgtype.UUID, name, path, content string) {
		t.Helper()
		at = at.Add(time.Second)
		sum := sha256.Sum256([]byte(content))
		_, err := f.st.Queries().InsertArtifact(ctx, db.InsertArtifactParams{RunID: v.Row.ID, NodeID: node, Name: name, Path: path,
			Sha256: sum[:], Size: int64(len(content)), StoreUri: "inline:", MediaType: "text/markdown", Content: []byte(content),
			CreatedAt: pgtype.Timestamptz{Time: at, Valid: true}})
		require.NoError(t, err)
	}
	paths := func() []string {
		t.Helper()
		items, err := f.svc.ListInbox(ctx, "lou", "p")
		require.NoError(t, err)
		require.Len(t, items, 1)
		var out []string
		for _, a := range items[0].Artifacts {
			out = append(out, fmt.Sprintf("%s:%s@%d", a.NodeKey, a.Path, a.Size))
		}
		return out
	}

	require.Empty(t, paths())
	add(build, "spec", "docs/spec.md", "v1")
	add(build, "design", "docs/design.md", "design")
	add(build, "spec", "docs/spec.md", "v2 longer")
	add(review, "notes", "docs/spec.md", "same path, other node")
	require.Equal(t, []string{"review:docs/spec.md@21", "build:docs/spec.md@9", "build:docs/design.md@6"}, paths(),
		"the older spec is replaced by the newer one")

	for i := range MaxInboxArtifacts {
		add(build, "log", fmt.Sprintf("logs/%02d.txt", i), "x")
	}
	got := paths()
	require.Len(t, got, MaxInboxArtifacts)
	require.Equal(t, "build:logs/19.txt@1", got[0])
}
