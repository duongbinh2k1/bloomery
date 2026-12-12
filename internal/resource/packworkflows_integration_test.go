//go:build integration

package resource

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// starterPack ships two workflows. version and review's role vary per test.
func starterPack(version, reviewRole, review string) string {
	return `
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: starter, scope: org}
spec:
  version: ` + version + `
  roles: [Author, Reviewer]
  workflows:
    - name: fix-issue
      spec:
        inputs: {requirement: {type: string, required: true}}
        triggers:
          issue: {label: bloomery, inputs: {requirement: "${{ issue.title }}"}}
        start: implement
        nodes:
          implement: {type: agent, runBy: Author, agent: ba-writer, prompt: "${{ inputs.requirement }}", next: review}
          review: {type: human, approvers: {role: ` + reviewRole + `}, next: done}
          done: {type: wait, signal: go}
    - name: ` + review + `
      spec:
        start: approve
        nodes:
          approve: {type: human, approvers: {role: Reviewer}}`
}

func TestPackWorkflowAdmission(t *testing.T) {
	e := newEnv(t)
	e.seed(t)

	// A role the pack does not declare, and a workflow listed twice.
	_, err := e.apply(t, starterPack("1.0.0", "SA", "fix-issue"))
	ae := requireReason(t, err, ReasonInvalid)
	paths := make([]string, len(ae.Problems))
	for i, p := range ae.Problems {
		paths[i] = p.Path
	}
	require.ElementsMatch(t, []string{"spec.workflows[0].spec.nodes.review.approvers.role", "spec.workflows[1].name"}, paths)

	// A pack workflow may not loosen the unit chain above the pack.
	_, err = e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: loose, scope: unit/dev-center}
spec:
  version: 1.0.0
  workflows:
    - name: w
      spec:
        start: a
        nodes:
          a: {type: wait, signal: go, policy: {mandatory: {agent: {maxTurns: 45}}}}`)
	ae = requireReason(t, err, ReasonPolicyViolation)
	require.Equal(t, "node/a", ae.Violations[0].Layer)

	e.mustApply(t, starterPack("1.0.0", "Reviewer", "sign-off"))
}

func TestPackWorkflowResolution(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)
	e.mustApply(t, starterPack("1.0.0", "Reviewer", "sign-off"))
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: local, url: /tmp/core-gl}
  jobRoles: {BA: [alice], SA: [bob, carol], Dev: [dave], QA: [erin]}
  packs: [{name: starter, version: ^1.0.0, roleMapping: {Author: Dev}}]`)

	// The project overrides sign-off with its own workflow of that name.
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: sign-off, scope: project/core-gl}
spec:
  start: approve
  nodes:
    approve: {type: human, approvers: {role: SA}}`)

	wfs, err := e.svc.ListWorkflows(ctx, "core-gl")
	require.NoError(t, err)
	sources := map[string]string{}
	for _, w := range wfs {
		sources[w.Name] = w.Source
	}
	require.Equal(t, map[string]string{"sign-off": SourceProject, "fix-issue": "pack/starter@1.0.0"}, sources)

	triggers, err := e.svc.IssueTriggers(ctx, "core-gl")
	require.NoError(t, err)
	require.Contains(t, triggers, "fix-issue")

	eff, err := e.svc.ExplainPolicy(ctx, "core-gl", "fix-issue", "implement", "")
	require.NoError(t, err)
	require.Equal(t, "unit/dev-center", eff.Explain["agent.maxTurns"].ValueLayer)

	// Reviewer is neither a job role of the project nor mapped: nobody could
	// approve, so the run is refused.
	_, err = e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "fix-issue", "")
	ae := requireReason(t, err, ReasonInvalid)
	require.Contains(t, ae.Error(), "[Reviewer]")

	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: local, url: /tmp/core-gl}
  jobRoles: {BA: [alice], SA: [bob, carol], Dev: [dave], QA: [erin]}
  packs: [{name: starter, version: ^1.0.0, roleMapping: {Author: Dev, Reviewer: SA}}]`)
	in, err := e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "fix-issue", "")
	require.NoError(t, err)
	require.Equal(t, "pack/starter@1.0.0", in.WorkflowSource)
	require.Equal(t, int64(1), in.WorkflowGeneration, "the pack's generation")
	require.Contains(t, in.AgentProfiles, "ba-writer", "references resolve from the project's scope")

	// A new pack version reaches new runs.
	e.mustApply(t, starterPack("1.1.0", "Reviewer", "sign-off"))
	in, err = e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "fix-issue", "")
	require.NoError(t, err)
	require.Equal(t, "pack/starter@1.1.0", in.WorkflowSource)
	require.Equal(t, int64(2), in.WorkflowGeneration)

	in, err = e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "sign-off", "")
	require.NoError(t, err)
	require.Equal(t, SourceProject, in.WorkflowSource)

	_, err = e.svc.RunInputs(ctx, e.svc.store.Queries(), "core-gl", "missing", "")
	require.True(t, errors.Is(err, ErrNotFound), "got %v", err)
}
