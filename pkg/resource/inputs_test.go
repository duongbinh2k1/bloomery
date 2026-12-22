package resource

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInputSpecCheck(t *testing.T) {
	list := InputSpec{Type: "array", Items: map[string]any{"type": "object", "required": []any{"title"}}}
	for name, tc := range map[string]struct {
		spec InputSpec
		v    any
		want string // "" passes
	}{
		"string":                     {InputSpec{Type: "string"}, "x", ""},
		"number for a string":        {InputSpec{Type: "string"}, 1.0, "/: got number, want string"},
		"whole float for an integer": {InputSpec{Type: "integer"}, 3.0, ""},
		"int64 for an integer":       {InputSpec{Type: "integer"}, int64(3), ""},
		"fraction for an integer":    {InputSpec{Type: "integer"}, 3.5, "want integer"},
		"null":                       {InputSpec{Type: "string"}, nil, "/: got null, want string"},
		"items match":                {list, []any{map[string]any{"title": "a"}}, ""},
		"an item does not match":     {list, []any{map[string]any{"title": "a"}, map[string]any{}}, "/1: missing property 'title'"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.spec.Check(tc.v)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
}
