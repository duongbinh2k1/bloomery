package runs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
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
	got, err := triggerInputs(tr, scm.IssueEvent{Number: "7", Title: "Search", Labels: []string{"a", "b"}})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"requirement": "#7 Search b"}, got)
}
