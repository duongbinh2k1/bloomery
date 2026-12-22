package runs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func TestCheckInputsReportsEveryProblem(t *testing.T) {
	wf := api.WorkflowSpec{Inputs: map[string]api.InputSpec{
		"title": {Type: "string", Required: true}, "count": {Type: "integer"}, "strict": {Type: "boolean", Required: true}}}
	require.NoError(t, checkInputs(wf, map[string]any{"title": "x", "strict": false}))
	require.NoError(t, checkInputs(wf, map[string]any{"title": "x", "strict": true, "count": 2.0}))

	var ae *resource.AdmissionError
	require.ErrorAs(t, checkInputs(wf, map[string]any{"title": 7.0, "count": "two", "extra": 1.0}), &ae)
	require.Equal(t, []resource.Problem{
		{Path: "inputs.count", Message: "/: got string, want integer"},
		{Path: "inputs.extra", Message: "the workflow does not declare this input"},
		{Path: "inputs.strict", Message: "required input is missing"},
		{Path: "inputs.title", Message: "/: got number, want string"},
	}, ae.Problems)
}

// A literal of the wrong type is known before the run starts; a template
// only once it renders.
func TestCheckWithLiterals(t *testing.T) {
	called := api.WorkflowSpec{Inputs: map[string]api.InputSpec{"count": {Type: "integer"}, "version": {Type: "string"},
		"ids": {Type: "array", Items: map[string]any{"type": "integer"}}}}
	require.NoError(t, checkWith("wf", "call", called, map[string]any{"count": "3", "version": "1.4", "ids": []any{1.0}}))
	require.NoError(t, checkWith("wf", "call", called, map[string]any{"count": "${{ inputs.n }}", "ids": []any{"${{ inputs.n }}"}}))

	var ae *resource.AdmissionError
	require.ErrorAs(t, checkWith("wf", "call", called, map[string]any{"count": "abc", "version": 1.4}), &ae)
	require.Equal(t, []resource.Problem{
		{Path: "spec.nodes.call.with.count", Message: "/: got string, want integer"},
		{Path: "spec.nodes.call.with.version", Message: "/: got number, want string"},
	}, ae.Problems)
}
