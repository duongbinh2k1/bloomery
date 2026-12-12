package knowledge

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestLessonScope(t *testing.T) {
	require.Equal(t, "project/shop", lessonScope("shop", []string{"retail", "web"}, api.LessonProject))
	require.Equal(t, "unit/retail/web", lessonScope("shop", []string{"retail", "web"}, api.LessonUnit))
	require.Equal(t, "org", lessonScope("shop", nil, api.LessonUnit), "a project directly under the org")
	require.Equal(t, "org", lessonScope("shop", []string{"retail"}, api.LessonOrg))
}

func TestLessonsConnectorAdmission(t *testing.T) {
	src := func(spec map[string]any) api.Object {
		raw, err := json.Marshal(spec)
		require.NoError(t, err)
		return api.Object{Kind: api.KindKnowledgeSource, Metadata: api.Metadata{Name: "lessons", Scope: "org"}, Spec: raw}
	}
	cs := Connectors{}
	require.NoError(t, cs.Admit(t.Context(), src(map[string]any{"connector": "lessons"})), "builtin: needs no configuration")
	require.ErrorContains(t, cs.Admit(t.Context(), src(map[string]any{"connector": "lessons", "config": map[string]any{"root": "x"}})),
		"takes no config")
	require.ErrorContains(t, cs.Admit(t.Context(), src(map[string]any{"connector": "git"})), `(knowledge.connectors: [lessons])`)
}
