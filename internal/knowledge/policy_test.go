package knowledge

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestDenied(t *testing.T) {
	src := func(name, class string) resource.KnowledgeSource {
		return resource.KnowledgeSource{Name: name, Spec: api.KnowledgeSourceSpec{Classification: class}}
	}
	cases := []struct {
		name   string
		src    resource.KnowledgeSource
		values map[string]any
		whose  string
		want   string
	}{
		{"no limits", src("adrs", ""), map[string]any{}, "", ""},
		{"allowed list from the merge", src("hr", ""), map[string]any{"knowledge.allowedSources": []string{"adrs"}}, "",
			"not in policy knowledge.allowedSources"},
		{"allowed list from a JobSpec", src("hr", ""), map[string]any{"knowledge.allowedSources": []any{"adrs"}}, "the task's ",
			"not in the task's policy knowledge.allowedSources"},
		{"in the allowed list", src("adrs", ""), map[string]any{"knowledge.allowedSources": []any{"adrs"}}, "", ""},
		{"unset classification is internal", src("adrs", ""), map[string]any{"knowledge.maxClassification": "public"}, "the task's ",
			"classified internal, above the task's policy knowledge.maxClassification public"},
		{"at the ceiling", src("adrs", "confidential"), map[string]any{"knowledge.maxClassification": "confidential"}, "", ""},
		{"above the ceiling", src("adrs", "restricted"), map[string]any{"knowledge.maxClassification": "confidential"}, "",
			"classified restricted, above policy knowledge.maxClassification confidential"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, denied(c.src, c.values, c.whose))
		})
	}
}
