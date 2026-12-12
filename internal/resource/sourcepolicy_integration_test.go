//go:build integration

package resource

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ADR 0041: a Policy's whenStartedBy bodies are layers for runs from one
// source, after the Workflow's, checked against the chain above them.
func TestPolicyWhenStartedBy(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)
	e.mustApply(t, designWorkflowYAML(t))

	_, err := e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 50}, evidence: {required: true}}
  whenStartedBy:
    email: {mandatory: {agent: {maxTurns: 5}}}`)
	ae := requireReason(t, err, ReasonInvalid)
	require.Contains(t, ae.Error(), "unknown run source")

	_, err = e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 50}, evidence: {required: true}}
  whenStartedBy:
    issue: {mandatory: {agent: {maxTurns: 90}}}`)
	ae = requireReason(t, err, ReasonPolicyViolation)
	require.Equal(t, "org/startedBy:issue", ae.Violations[0].Layer, "a source layer may only tighten its own scope's")

	_, err = e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 50}, evidence: {required: true}}
  whenStartedBy:
    issue: {mandatory: {agent: {maxTurns: 10}, knowledge: {maxClassification: internal}}}
    nope: {mandatory: {agent: {maxTurns: 10}}}`)
	requireReason(t, err, ReasonInvalid)

	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 50}, evidence: {required: true}}
  whenStartedBy:
    issue: {mandatory: {agent: {maxTurns: 10}, knowledge: {maxClassification: internal}}}`)

	_, err = e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center}
spec:
  mandatory: {agent: {maxTurns: 40}}
  defaults: {verify: {maxFixRounds: 3}}
  whenStartedBy:
    issue: {mandatory: {agent: {maxTurns: 20}}}`)
	ae = requireReason(t, err, ReasonPolicyViolation)
	require.Equal(t, "unit/dev-center/startedBy:issue", ae.Violations[0].Layer, "the org's issue layer binds the unit's")
	require.Equal(t, "org/startedBy:issue", ae.Violations[0].LimitLayer)

	eff, err := e.svc.ExplainPolicy(ctx, "core-gl", "feature-delivery", "", api.RunSourceIssue)
	require.NoError(t, err)
	require.Equal(t, int64(10), eff.Explain["agent.maxTurns"].Value)
	require.Equal(t, "org/startedBy:issue", eff.Explain["agent.maxTurns"].MandatoryLayer)
	require.Equal(t, "internal", eff.Explain["knowledge.maxClassification"].Value)

	manual, err := e.svc.ExplainPolicy(ctx, "core-gl", "feature-delivery", "", api.RunSourceManual)
	require.NoError(t, err)
	require.Equal(t, int64(40), manual.Explain["agent.maxTurns"].Value, "other sources keep the usual rules")

	_, err = e.svc.ExplainPolicy(ctx, "core-gl", "", "", "email")
	requireReason(t, err, ReasonInvalid)

	in, err := e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "feature-delivery", api.RunSourceIssue)
	require.NoError(t, err)
	last := in.Layers[len(in.Layers)-1]
	require.Equal(t, "org/startedBy:issue", last.Name, "source layers come after the workflow's")
	require.Equal(t, int64(10), in.Effective.Values["agent.maxTurns"])
}
