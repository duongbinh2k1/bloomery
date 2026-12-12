package expr

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// ADR 0046: touches(changes, glob) routes on what a node changed and
// fails closed on a truncated list.
func TestTouches(t *testing.T) {
	env := mustEnv(t, ContextNode)
	vars := func(changes map[string]any) Vars {
		v := sampleVars()
		v.Nodes = map[string]any{"impl": map[string]any{"changes": changes}}
		return v
	}
	changed := map[string]any{"files": []any{"core/ledger/post.go", "docs/readme.md"}, "truncated": false}
	for expr, want := range map[string]bool{
		`touches(nodes['impl'].changes, 'core/ledger/**')`:                                           true,
		`touches(nodes['impl'].changes, '**/*.md')`:                                                  true,
		`touches(nodes['impl'].changes, 'core/auth/**')`:                                             false,
		`touches(nodes['impl'].changes, 'core/*')`:                                                   false,
		`nodes['impl'].changes.files.exists(f, f.startsWith('docs/'))`:                               true,
		`!touches(nodes['impl'].changes, 'migrations/**') && size(nodes['impl'].changes.files) == 2`: true,
	} {
		p, err := env.CompileBool(expr)
		require.NoError(t, err, expr)
		got, err := p.EvalBool(vars(changed))
		require.NoError(t, err, expr)
		require.Equal(t, want, got, expr)
	}

	p, err := env.CompileBool(`touches(nodes['impl'].changes, 'core/ledger/**')`)
	require.NoError(t, err)
	got, err := p.EvalBool(vars(map[string]any{"files": []any{"a.go"}, "truncated": true}))
	require.NoError(t, err)
	require.True(t, got, "a truncated list may hide the path: assume it is there")
	got, err = p.EvalBool(vars(map[string]any{"files": []any{}, "truncated": false}))
	require.NoError(t, err)
	require.False(t, got)

	bad, err := env.CompileBool(`touches(nodes['impl'].changes, 'core/[')`)
	require.NoError(t, err)
	_, err = bad.EvalBool(vars(changed))
	require.ErrorContains(t, err, "not a valid glob")
	notChanges, err := env.CompileBool(`touches(nodes['impl'], 'x')`)
	require.NoError(t, err)
	_, err = notChanges.EvalBool(vars(changed))
	require.ErrorContains(t, err, "must be a node's changes")
}
