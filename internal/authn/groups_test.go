package authn

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGroupsClaim(t *testing.T) {
	cases := []struct {
		name    string
		claims  map[string]any
		want    []string
		present bool
		err     bool
	}{
		{"absent", map[string]any{}, nil, false, false},
		{"null", map[string]any{"groups": nil}, nil, false, false},
		{"one string", map[string]any{"groups": "ops"}, []string{"ops"}, true, false},
		{"list sorted, deduplicated, blanks dropped", map[string]any{"groups": []any{"b", "a", "", " ", "b"}}, []string{"a", "b"}, true, false},
		{"empty list", map[string]any{"groups": []any{}}, []string{}, true, false},
		{"not strings", map[string]any{"groups": []any{"a", 2.0}}, nil, true, true},
		{"object", map[string]any{"groups": map[string]any{"a": true}}, nil, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok, err := groupsClaim(c.claims, "groups")
			require.Equal(t, c.present, ok)
			if c.err {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if len(c.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, c.want, got)
		})
	}
	require.Equal(t, []string{"c"}, diff([]string{"a", "b"}, []string{"a", "c"}))
	require.Empty(t, diff([]string{"a"}, []string{"a"}))
}
