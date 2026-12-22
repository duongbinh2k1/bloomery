package runs

import (
	"encoding/json"
	"fmt"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/schema"
)

// MaxFormBytes bounds submitted form values.
const MaxFormBytes = 64 << 10

// checkForm enforces that a node with a form is approved only through
// SubmitForm with values matching its schema, and returns the values to
// store (nil without a form).
func checkForm(runID, nodeKey string, form map[string]any, decision string, values map[string]any) ([]byte, error) {
	ref := "run/" + runID
	switch {
	case values == nil && form != nil && decision == engine.DecisionApprove:
		return nil, reject(ref, resource.ReasonInvalid, "node_key", "%s has a form: submit it with SubmitForm instead of approving", nodeKey)
	case values == nil:
		return nil, nil
	case form == nil:
		return nil, reject(ref, resource.ReasonInvalid, "node_key", "%s has no form", nodeKey)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, fmt.Errorf("encode form: %w", err)
	}
	if len(raw) > MaxFormBytes {
		return nil, reject(ref, resource.ReasonInvalid, "values", "form values must be at most %d bytes", MaxFormBytes)
	}
	sch, err := schema.CompileMap("form", form)
	if err != nil {
		return nil, reject(ref, resource.ReasonInvalid, "node_key", "%s: %v", nodeKey, err)
	}
	if err := sch.Validate(raw); err != nil {
		return nil, reject(ref, resource.ReasonInvalid, "values", "form values do not match the schema: %v", err)
	}
	return raw, nil
}
