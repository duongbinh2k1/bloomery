package runs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	validator "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
)

// MaxFormBytes bounds submitted form values.
const MaxFormBytes = 64 << 10

// checkForm enforces that a node with a form is approved only through
// SubmitForm with values matching its schema, and returns the values to
// store (nil without a form).
func checkForm(runID, nodeKey string, schema map[string]any, decision string, values map[string]any) ([]byte, error) {
	ref := "run/" + runID
	switch {
	case values == nil && schema != nil && decision == engine.DecisionApprove:
		return nil, reject(ref, resource.ReasonInvalid, "node_key", "%s has a form: submit it with SubmitForm instead of approving", nodeKey)
	case values == nil:
		return nil, nil
	case schema == nil:
		return nil, reject(ref, resource.ReasonInvalid, "node_key", "%s has no form", nodeKey)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode form: %w", err)
	}
	if len(raw) > MaxFormBytes {
		return nil, reject(ref, resource.ReasonInvalid, "values", "form values must be at most %d bytes", MaxFormBytes)
	}
	if err := validateForm(schema, raw); err != nil {
		return nil, reject(ref, resource.ReasonInvalid, "values", "%v", err)
	}
	return raw, nil
}

// validateForm checks raw against the node's JSON Schema.
func validateForm(schema map[string]any, raw []byte) error {
	sraw, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("form schema: %w", err)
	}
	sdoc, err := validator.UnmarshalJSON(bytes.NewReader(sraw))
	if err != nil {
		return fmt.Errorf("form schema: %w", err)
	}
	c := validator.NewCompiler()
	const url = "https://bloomery.dev/schemas/form.json"
	if err := c.AddResource(url, sdoc); err != nil {
		return fmt.Errorf("form schema: %w", err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		return fmt.Errorf("form schema: %w", err)
	}
	doc, err := validator.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("form values: %w", err)
	}
	if err := sch.Validate(doc); err != nil {
		var ve *validator.ValidationError
		if errors.As(err, &ve) {
			return fmt.Errorf("form values do not match the schema: %s", ve.Error())
		}
		return fmt.Errorf("form values: %w", err)
	}
	return nil
}
