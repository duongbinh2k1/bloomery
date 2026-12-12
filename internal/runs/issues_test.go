package runs

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestParseCommand(t *testing.T) {
	for text, want := range map[string]*issueCommand{
		"/bloomery run triage":           {verb: "run", arg: "triage"},
		"  /bloomery link ABC \nthanks!": {verb: "link", arg: "ABC"},
		"/bloomery":                      {},
		"/bloomery run a b":              {}, // extra words: usage
		"please /bloomery run triage":    nil,
		"/bloomeryx run triage":          nil,
		"lgtm\n/bloomery run triage":     nil, // only the first line counts
	} {
		got, ok := parseCommand(text)
		if want == nil {
			require.False(t, ok, text)
			continue
		}
		require.True(t, ok, text)
		require.Equal(t, *want, got, text)
	}
}

func TestTriggerInputs(t *testing.T) {
	tr := api.IssueTrigger{Inputs: map[string]string{"requirement": "#${{ issue.number }} ${{ issue.title }} ${{ issue.labels[1] }}"}}
	got, err := triggerInputs(tr, issueFields{number: "7", title: "Search", labels: []string{"a", "b"}}, "alice")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"requirement": "#7 Search b"}, got)
}

func TestFinalComment(t *testing.T) {
	s := &Service{publicURL: "https://bloomery.example.com/"}
	run := db.Run{ID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, Workflow: "fix-bug", Status: "failed"}
	id := audit.UUIDString(run.ID)
	got := s.finalComment(run, []db.MergeRequest{{ExternalID: "42", Url: "https://github.com/acme/billing/pull/42"}})
	require.Contains(t, got, "Bloomery run `"+id+"` of `fix-bug` ended: **failed**.")
	require.Contains(t, got, "- Merge request: [42](https://github.com/acme/billing/pull/42)")
	require.Contains(t, got, "[run "+id+"](https://bloomery.example.com/runs/"+id+")")

	s.publicURL = ""
	require.NotContains(t, s.finalComment(run, nil), "Run and evidence", "no link without publicURL")
}
