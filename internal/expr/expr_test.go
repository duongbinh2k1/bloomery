package expr

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func mustEnv(t *testing.T, ctx Context) *Env {
	t.Helper()
	env, err := NewEnv(ctx)
	require.NoError(t, err)
	return env
}

// Vars shaped like the design's feature-delivery example (DESIGN §8.1).
func sampleVars() Vars {
	return Vars{
		Inputs: map[string]any{"requirement": "Export invoices", "stories": []any{
			map[string]any{"id": "S1", "title": "CSV"},
		}},
		Run: map[string]any{"id": "r1", "branch": "bloomery/run-r1", "triggeredBy": "alice"},
		Nodes: map[string]any{
			"spec": map[string]any{
				"status":    "succeeded",
				"outputs":   map[string]any{"openQuestions": int64(0)},
				"artifacts": map[string]any{"spec": map[string]any{"path": "docs/spec.md"}},
			},
		},
		Artifacts: map[string]any{"spec": map[string]any{"path": "docs/spec.md"}},
		Now:       time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}
}

func TestCompileBoolAndEval(t *testing.T) {
	tests := []struct {
		name string
		expr string
		vars func(Vars) Vars
		want bool
	}{
		{
			name: "design gate example",
			expr: "'spec' in nodes['spec'].artifacts && nodes['spec'].outputs.openQuestions == 0",
			want: true,
		},
		{
			name: "missing artifact",
			expr: "'design' in nodes['spec'].artifacts",
			want: false,
		},
		{
			name: "two-arg exists macro still works",
			expr: "inputs.stories.exists(s, s.id == 'S1')",
			want: true,
		},
		{
			name: "feedback empty by default",
			expr: `feedback == ""`,
			want: true,
		},
		{
			name: "feedback set",
			expr: `feedback != ""`,
			vars: func(v Vars) Vars { v.Feedback = "fix X"; return v },
			want: true,
		},
		{
			name: "now() is the time passed in",
			expr: "now() == timestamp('2026-12-10T12:00:00Z')",
			want: true,
		},
		{
			name: "duration arithmetic",
			expr: "now() + duration('2h') > timestamp('2026-12-10T13:00:00Z')",
			want: true,
		},
		{
			name: "artifact() lookup",
			expr: "artifact('spec').path == 'docs/spec.md'",
			want: true,
		},
	}
	env := mustEnv(t, ContextNode)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prg, err := env.CompileBool(tt.expr)
			require.NoError(t, err)
			vars := sampleVars()
			if tt.vars != nil {
				vars = tt.vars(vars)
			}

			got, err := prg.EvalBool(vars)

			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestCompileRejects(t *testing.T) {
	tests := []struct {
		name string
		ctx  Context
		expr string
		bool bool
		want string
	}{
		{"syntax error", ContextNode, "inputs.a ==", false, "Syntax error"},
		{"undeclared variable", ContextNode, "secrets.token", false, "undeclared reference to 'secrets'"},
		{"item outside foreach", ContextNode, "item.id", false, "undeclared reference to 'item'"},
		{"signal outside wait", ContextForeach, "signal.payload", false, "undeclared reference to 'signal'"},
		{"gate must be bool", ContextNode, "'yes'", true, "must evaluate to bool"},
		{"has() on a variable is not CEL", ContextNode, "has(feedback)", false, "invalid argument to has() macro"},
		{"too long", ContextNode, "inputs.a == '" + string(make([]byte, MaxExpressionLength)) + "'", false, "size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := mustEnv(t, tt.ctx)
			var err error
			if tt.bool {
				_, err = env.CompileBool(tt.expr)
			} else {
				_, err = env.Compile(tt.expr)
			}
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestContextVariables(t *testing.T) {
	foreach := mustEnv(t, ContextForeach)
	prg, err := foreach.CompileBool("item.id == 'S1' && index == 0")
	require.NoError(t, err)
	vars := sampleVars()
	vars.Item = map[string]any{"id": "S1"}
	ok, err := prg.EvalBool(vars)
	require.NoError(t, err)
	require.True(t, ok)

	wait := mustEnv(t, ContextWait)
	prg, err = wait.CompileBool("signal.payload.ref == run.branch")
	require.NoError(t, err)
	vars = sampleVars()
	vars.Signal = map[string]any{"payload": map[string]any{"ref": "bloomery/run-r1"}}
	ok, err = prg.EvalBool(vars)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestEvalCostLimit(t *testing.T) {
	big := make([]any, 1000)
	for i := range big {
		big[i] = int64(i)
	}
	env := mustEnv(t, ContextNode)
	prg, err := env.Compile("inputs.big.map(x, inputs.big.map(y, x + y)).size()")
	require.NoError(t, err)

	_, err = prg.Eval(Vars{Inputs: map[string]any{"big": big}})

	require.ErrorIs(t, err, ErrCostLimit)
}

func TestEvalRuntimeError(t *testing.T) {
	env := mustEnv(t, ContextNode)
	prg, err := env.CompileBool("nodes['missing'].status == 'succeeded'")
	require.NoError(t, err)
	_, err = prg.EvalBool(sampleVars())
	require.ErrorContains(t, err, "no such key")
}

func TestEvalList(t *testing.T) {
	env, err := NewEnv(ContextNode)
	require.NoError(t, err)
	prg, err := env.Compile("inputs.stories")
	require.NoError(t, err)
	got, err := prg.EvalList(Vars{Inputs: map[string]any{"stories": []any{map[string]any{"id": "S1"}, int64(2)}}})
	require.NoError(t, err)
	require.Equal(t, []any{map[string]any{"id": "S1"}, float64(2)}, got)
	prg, err = env.Compile("inputs.n")
	require.NoError(t, err)
	_, err = prg.EvalList(Vars{Inputs: map[string]any{"n": 3}})
	require.ErrorContains(t, err, "want a list")
}
