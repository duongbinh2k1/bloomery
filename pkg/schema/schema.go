// Package schema validates JSON documents against JSON Schemas: resource
// kinds, forms, run inputs, agent outputs and artifact contracts. It is the
// one place that compiles a schema, so all of them follow the same rules.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	validator "github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// baseURL names compiled schemas; nothing is ever fetched from it.
const baseURL = "https://bloomery.dev/schemas/"

// Schema is a compiled JSON Schema, safe for concurrent use.
type Schema struct {
	s *validator.Schema
}

// Error lists why a document does not match its schema, one
// "/path: message" per problem, sorted.
type Error struct {
	Causes []string
}

func (e *Error) Error() string { return strings.Join(e.Causes, "; ") }

// noLoader refuses every external $ref: a schema written by a user must not
// make the server or the runner read a file or a URL.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("external reference %q is not allowed", url)
}

// Compile compiles the JSON Schema raw; name identifies it in errors.
func Compile(name string, raw []byte) (*Schema, error) {
	doc, err := validator.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	c := validator.NewCompiler()
	c.UseLoader(noLoader{})
	url := baseURL + name + ".json"
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	return &Schema{s: s}, nil
}

// CompileMap is Compile for a schema held as a decoded JSON object, as
// resources carry them.
func CompileMap(name string, m map[string]any) (*Schema, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	return Compile(name, raw)
}

// Validate checks the JSON document data. A mismatch is an *Error.
func (s *Schema) Validate(data []byte) error {
	inst, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	err = s.s.Validate(inst)
	var ve *validator.ValidationError
	if errors.As(err, &ve) {
		return &Error{Causes: causes(ve)}
	}
	return err
}

// ValidateValue checks a decoded JSON value, such as a map[string]any.
func (s *Schema) ValidateValue(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("not representable as JSON: %w", err)
	}
	return s.Validate(raw)
}

// causes flattens the validator's error tree into its leaves.
func causes(ve *validator.ValidationError) []string {
	printer := message.NewPrinter(language.English)
	var out []string
	var walk func(e *validator.ValidationError)
	walk = func(e *validator.ValidationError) {
		if len(e.Causes) == 0 {
			out = append(out, "/"+strings.Join(e.InstanceLocation, "/")+": "+e.ErrorKind.LocalizedString(printer))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	sort.Strings(out)
	return out
}
