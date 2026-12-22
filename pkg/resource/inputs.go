package resource

import (
	"encoding/json"
	"maps"

	"github.com/duongbinh2k1/bloomery/pkg/schema"
)

// Schema is the JSON Schema of the input's values.
func (s InputSpec) Schema() map[string]any {
	out := map[string]any{"type": s.Type}
	if s.Items != nil {
		out["items"] = maps.Clone(s.Items)
	}
	return out
}

// Parse reads the input's value from text, such as a command-line flag or a
// rendered template: a string input is the text as it is, any other is the
// JSON it holds. Text that is not JSON stays text, for Check to report.
func (s InputSpec) Parse(text string) any {
	var v any
	if s.Type == "string" || json.Unmarshal([]byte(text), &v) != nil {
		return text
	}
	return v
}

// Resolve turns a subflow's `with` value into the input's value and checks
// it. Templates render to text, so a string is parsed; templates nested in
// a list or map stay the text they render to.
func (s InputSpec) Resolve(v any) (any, error) {
	if text, ok := v.(string); ok {
		v = s.Parse(text)
	}
	return v, s.Check(v)
}

// Check reports how v, a decoded JSON value, differs from the declared
// type. A run's inputs and a subflow's rendered ones are both held to it.
func (s InputSpec) Check(v any) error {
	c, err := schema.CompileMap("input", s.Schema())
	if err != nil {
		return err
	}
	return c.ValidateValue(v)
}
