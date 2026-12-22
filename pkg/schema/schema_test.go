package schema

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateListsEveryProblem(t *testing.T) {
	s, err := CompileMap("outputs", map[string]any{"type": "object", "required": []any{"summary"},
		"properties": map[string]any{"summary": map[string]any{"type": "string"}, "count": map[string]any{"type": "integer"}}})
	require.NoError(t, err)

	require.NoError(t, s.ValidateValue(map[string]any{"summary": "ok", "count": 3.0}), "3.0 is an integer in JSON")
	require.NoError(t, s.Validate([]byte(`{"summary":"ok"}`)))

	err = s.ValidateValue(map[string]any{"count": "three"})
	var e *Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, []string{"/: missing property 'summary'", "/count: got string, want integer"}, e.Causes)

	require.ErrorContains(t, s.Validate([]byte("{")), "not valid JSON")
}

func TestCompileRejects(t *testing.T) {
	_, err := CompileMap("form", map[string]any{"type": 7})
	require.ErrorContains(t, err, "schema form")
	_, err = Compile("form", []byte("{"))
	require.ErrorContains(t, err, "schema form")
}

// A user's schema must not read files or URLs of the host it is compiled on.
func TestCompileRefusesExternalReferences(t *testing.T) {
	file := filepath.Join(t.TempDir(), "other.json")
	require.NoError(t, os.WriteFile(file, []byte(`{"type":"string"}`), 0o600))
	for _, ref := range []string{"file://" + file, "https://example.com/x.json"} {
		_, err := CompileMap("outputs", map[string]any{"$ref": ref})
		require.ErrorContains(t, err, "not allowed", ref)
	}
	_, err := CompileMap("outputs", map[string]any{"$ref": "#/$defs/x", "$defs": map[string]any{"x": map[string]any{"type": "string"}}})
	require.NoError(t, err, "references inside the schema work")
}
