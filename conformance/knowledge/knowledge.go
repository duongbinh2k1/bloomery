// Package knowledge is the conformance suite for knowledge.Connector (ADR
// 0026, DESIGN §23.4).
package knowledge

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
)

// Fixture drives the system behind a connector.
type Fixture struct {
	// Source reads Markdown (`**/*.md`) from the fixture's documents.
	Source plugin.Config
	// Outside is a source config the connector must refuse: it points
	// outside what the server allows.
	Outside plugin.Config
	// Write makes the source hold exactly docs (path → text).
	Write func(t *testing.T, docs map[string]string)
}

// Run checks c against the connector contract.
func Run(t *testing.T, c knowledge.Connector, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, c.Info().Name)
	require.NoError(t, c.Validate(fx.Source))
	err := c.Validate(fx.Outside)
	require.ErrorIs(t, err, knowledge.ErrInvalidSource, "a source outside the connector's limits is refused")
	_, err = c.Sync(ctx, fx.Outside, "")
	require.ErrorIs(t, err, knowledge.ErrInvalidSource, "Sync checks the source too")

	fx.Write(t, map[string]string{
		"README.md":        "# Handbook\n\nStart here.\n",
		"adr/0001-rest.md": "# Use REST\n\nAll services expose REST.\n",
		"notes.txt":        "not Markdown",
		"adr/binary.md":    "\xff\xfe",
	})
	first, err := c.Sync(ctx, fx.Source, "")
	require.NoError(t, err)
	require.True(t, first.Complete, "the first sync lists the whole source")
	require.NotEmpty(t, first.Cursor)
	byID := docsByID(first.Documents)
	require.Len(t, byID, 2, "only valid UTF-8 documents matching the paths")
	require.Equal(t, "Use REST", byID["adr/0001-rest.md"].Title)
	require.Contains(t, byID["adr/0001-rest.md"].Text, "All services expose REST.")
	require.NotEmpty(t, byID["README.md"].Version)

	again, err := c.Sync(ctx, fx.Source, first.Cursor)
	require.NoError(t, err)
	require.Empty(t, again.Documents, "nothing changed")
	require.Empty(t, again.Deleted)
	require.Equal(t, first.Cursor, again.Cursor)

	fx.Write(t, map[string]string{
		"README.md":        "# Handbook\n\nStart here.\n",
		"adr/0001-rest.md": "# Use gRPC\n\nInternal services expose gRPC.\n",
	})
	next, err := c.Sync(ctx, fx.Source, first.Cursor)
	require.NoError(t, err)
	require.NotEqual(t, first.Cursor, next.Cursor)
	changed := docsByID(next.Documents)
	require.Equal(t, "Use gRPC", changed["adr/0001-rest.md"].Title)
	require.NotEqual(t, byID["adr/0001-rest.md"].Version, changed["adr/0001-rest.md"].Version)
	if next.Complete {
		require.Equal(t, byID["README.md"].Version, changed["README.md"].Version, "an unchanged document keeps its version")
	}

	fx.Write(t, map[string]string{"README.md": "# Handbook\n\nStart here.\n"})
	gone, err := c.Sync(ctx, fx.Source, next.Cursor)
	require.NoError(t, err)
	if gone.Complete {
		require.NotContains(t, docsByID(gone.Documents), "adr/0001-rest.md")
	} else {
		require.Contains(t, gone.Deleted, "adr/0001-rest.md")
	}
}

func docsByID(docs []knowledge.Document) map[string]knowledge.Document {
	out := map[string]knowledge.Document{}
	for _, d := range docs {
		out[d.ID] = d
	}
	return out
}
