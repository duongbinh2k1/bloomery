package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/schema"
)

// errOutputsInvalid is the code of a task whose outputs are not a JSON
// object or do not match the node's outputsSchema (DESIGN §15.3).
const errOutputsInvalid = "outputs_invalid"

// outputsNote shows the agent the schema its outputs are checked against;
// "" when the node declares none.
func outputsNote(outputsSchema map[string]any) (string, error) {
	if outputsSchema == nil {
		return "", nil
	}
	raw, err := json.MarshalIndent(outputsSchema, "", "  ")
	if err != nil {
		return "", fail("invalid_jobspec", "outputsSchema: %v", err)
	}
	return "\n\nThis task's outputs are required and must match this JSON Schema, or the task fails:\n\n```json\n" + string(raw) + "\n```\n\n", nil
}

// readOutputs reads the outputs file; none when the task wrote no file.
func readOutputs(ctx context.Context, sb sandbox.Sandbox) (map[string]any, error) {
	files, err := sb.GetFiles(ctx, []string{outputsPath})
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, fail(errOutputsInvalid, "read %s: %v", outputsPath, err)
	}
	var out map[string]any
	if err := json.Unmarshal(files[0].Data, &out); err != nil {
		return nil, fail(errOutputsInvalid, "%s is not a JSON object: %v", outputsPath, err)
	}
	if out == nil { // the file holds null
		return nil, fail(errOutputsInvalid, "%s is not a JSON object", outputsPath)
	}
	return out, nil
}

// compileOutputs compiles the node's outputsSchema; nil when it declares
// none. Called before the work, so a schema that cannot be used costs no
// agent run.
func compileOutputs(outputsSchema map[string]any) (*schema.Schema, error) {
	if outputsSchema == nil {
		return nil, nil
	}
	s, err := schema.CompileMap("outputs", outputsSchema)
	if err != nil {
		return nil, fail("invalid_jobspec", "outputsSchema: %v", err)
	}
	return s, nil
}

// checkOutputs holds a task's outputs, whatever they came from, to the
// node's outputsSchema.
func checkOutputs(s *schema.Schema, outputs map[string]any) error {
	if s == nil {
		return nil
	}
	if outputs == nil {
		outputs = map[string]any{}
	}
	if err := s.ValidateValue(outputs); err != nil {
		return fail(errOutputsInvalid, "outputs do not match the node's outputsSchema: %v", err)
	}
	return nil
}
