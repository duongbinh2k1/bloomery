package expr

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTemplateRender(t *testing.T) {
	tests := []struct {
		name string
		tmpl string
		want string
	}{
		{"no expressions", "plain text", "plain text"},
		{"string value", "Spec for: ${{ inputs.requirement }}", "Spec for: Export invoices"},
		{"no spaces", "${{inputs.requirement}}!", "Export invoices!"},
		{"several", "${{ run.id }}/${{ run.branch }}", "r1/bloomery/run-r1"},
		{"number as JSON", "q=${{ nodes['spec'].outputs.openQuestions }}", "q=0"},
		{"map as JSON", "${{ {'a': 1} }}", `{"a":1}`},
		{"closing braces inside a string", "${{ 'x}}y' }}", "x}}y"},
		{"nested map braces", "${{ {'a': {'b': 2}}.a.b }}", "2"},
		{
			name: "design prompt with feedback ternary",
			tmpl: `Write a spec. ${{ feedback != "" ? "Previous feedback: " + feedback : "" }}`,
			want: "Write a spec. ",
		},
		{"artifact path", "Design from ${{ artifact('spec').path }}", "Design from docs/spec.md"},
		{"escaped quote in string", `${{ 'it\'s' }}`, "it's"},
	}
	env := mustEnv(t, ContextNode)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpl, err := env.ParseTemplate(tt.tmpl)
			require.NoError(t, err)

			got, err := tmpl.Render(sampleVars())

			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestParseTemplateRejects(t *testing.T) {
	tests := []struct{ name, tmpl, want string }{
		{"unterminated", "hello ${{ inputs.a ", "unterminated"},
		{"unterminated string", "${{ 'abc }}", "unterminated"},
		{"empty expression", "${{ }}", "empty expression"},
		{"bad expression", "${{ nope.x }}", "undeclared reference to 'nope'"},
		{"item outside foreach", "${{ item.id }}", "undeclared reference to 'item'"},
	}
	env := mustEnv(t, ContextNode)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := env.ParseTemplate(tt.tmpl)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestTemplateInForeachContext(t *testing.T) {
	env := mustEnv(t, ContextForeach)
	tmpl, err := env.ParseTemplate("Implement story ${{ item.id }}: ${{ item.title }}")
	require.NoError(t, err)
	vars := sampleVars()
	vars.Item = map[string]any{"id": "S1", "title": "CSV"}
	got, err := tmpl.Render(vars)
	require.NoError(t, err)
	require.Equal(t, "Implement story S1: CSV", got)
	require.True(t, tmpl.HasExpressions())
}

func TestTriggerTemplatesSeeOnlyTheIssue(t *testing.T) {
	env, err := NewEnv(ContextTrigger)
	require.NoError(t, err)
	tpl, err := env.ParseTemplate("${{ issue.title }}\n\n${{ issue.body }} (#${{ issue.number }})")
	require.NoError(t, err)
	out, err := tpl.Render(Vars{Issue: map[string]any{"title": "Add search", "body": "As a user…", "number": "12"}})
	require.NoError(t, err)
	require.Equal(t, "Add search\n\nAs a user… (#12)", out)
	for _, bad := range []string{"${{ inputs.x }}", "${{ run.id }}", "${{ now() }}"} {
		_, err := env.ParseTemplate(bad)
		require.Error(t, err, bad)
	}
}
