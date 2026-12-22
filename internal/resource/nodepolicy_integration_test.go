//go:build integration

package resource

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// ADR 0080: a policy tightened after the workflow was applied turns its
// node layer into a violation, which refuses the run instead of failing it
// at that node.
func TestRunStartRefusesViolatingNodePolicy(t *testing.T) {
	for name, node := range map[string]string{
		"node":             `{type: script, run: "true", policy: {mandatory: {agent: {maxTurns: 30}}}}`,
		"foreach template": `{type: foreach, items: "[1]", template: {type: script, run: "true", policy: {mandatory: {agent: {maxTurns: 30}}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.seed(t)
			e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  start: a
  nodes:
    a: `+node)
			_, err := e.svc.RunInputs(t.Context(), e.svc.store.Queries(), "core-gl", "wf", "")
			require.NoError(t, err)

			e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center}
spec: {mandatory: {agent: {maxTurns: 25}}}`)
			_, err = e.svc.RunInputs(t.Context(), e.svc.store.Queries(), "core-gl", "wf", "")
			ae := requireReason(t, err, ReasonPolicyViolation)
			require.Equal(t, "node/a", ae.Violations[0].Layer)
		})
	}
}
