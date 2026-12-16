//go:build integration

package runs

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

const subflowFixtures = `
kind: Workflow
metadata: {name: check, scope: project/p}
spec:
  inputs: {target: {type: string, required: true}}
  outputs: {checked: "${{ inputs.target }}"}
  start: ask
  nodes:
    ask: {type: human, approvers: {role: Lead, count: 1}}
---
kind: Workflow
metadata: {name: outer, scope: project/p}
spec:
  start: call
  nodes:
    call: {type: subflow, workflow: check, with: {target: "api-${{ run.triggeredBy }}"}, next: after}
    after: {type: wait, signal: go}
---
kind: Workflow
metadata: {name: loop-a, scope: project/p}
spec:
  start: c
  nodes:
    c: {type: subflow, workflow: loop-b}
---
kind: Workflow
metadata: {name: loop-b, scope: project/p}
spec:
  start: c
  nodes:
    c: {type: subflow, workflow: loop-a}
---
kind: Workflow
metadata: {name: no-target, scope: project/p}
spec:
  start: c
  nodes:
    c: {type: subflow, workflow: check}
`

func applyYAML(t *testing.T, f fx, docs string) {
	t.Helper()
	dec := yaml.NewDecoder(strings.NewReader(docs))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			return
		}
		doc["apiVersion"] = api.APIVersion
		obj, err := api.Parse(doc)
		require.NoError(t, err)
		_, err = f.res.Apply(t.Context(), "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
}

// childOf returns the run the node's subflow started.
func childOf(t *testing.T, v View, key string) string {
	t.Helper()
	for _, n := range v.State.Nodes {
		if n.Key != key {
			continue
		}
		for _, c := range v.State.Children {
			if c.NodeID == n.ID {
				return c.ID
			}
		}
	}
	t.Fatalf("node %s started no run", key)
	return ""
}

func nodeStatus(v View, key string) engine.NodeStatus {
	for _, n := range v.State.Nodes {
		if n.Key == key {
			return n.Status
		}
	}
	return ""
}

// ADR 0044: a subflow node runs a frozen workflow as a child run, waits
// for it and takes its outputs.
func TestSubflowRunsChildAndTakesOutputs(t *testing.T) {
	f := setup(t)
	applyYAML(t, f, subflowFixtures)
	ctx := t.Context()

	v, err := f.svc.StartRun(ctx, "lea", "", "p", "outer", nil)
	require.NoError(t, err)
	require.Contains(t, v.Snap.Subflows, "check", "the called workflow is frozen with the run")
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "lea", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.NodeRunning, nodeStatus(v, "call"))
	cid := childOf(t, v, "call")

	c, err := f.svc.GetRun(ctx, "lea", cid)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"target": "api-lea"}, c.State.Run.Inputs)
	require.Equal(t, "lea", c.State.Run.TriggeredBy)
	require.Equal(t, v.State.Run.ID, c.State.Parent.ID)
	require.Equal(t, 1, c.State.Run.Depth)

	_, err = f.svc.Approve(ctx, "lou", cid, "ask", "ok")
	require.NoError(t, err)
	f.settle(t) // the child succeeds, then wakes its parent

	c, err = f.svc.GetRun(ctx, "lea", cid)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, c.State.Run.Status)
	v, err = f.svc.GetRun(ctx, "lea", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.NodeSucceeded, nodeStatus(v, "call"))
	for _, n := range v.State.Nodes {
		if n.Key == "call" {
			require.Equal(t, map[string]any{"checked": "api-lea"}, n.Outputs)
		}
	}
	require.Equal(t, engine.NodeWaitingSignal, nodeStatus(v, "after"))
}

// Canceling the parent ends the child; a lost wake is found by the sweeper.
func TestSubflowChildEndsWithParent(t *testing.T) {
	f := setup(t)
	applyYAML(t, f, subflowFixtures)
	ctx := t.Context()
	v, err := f.svc.StartRun(ctx, "lea", "", "p", "outer", nil)
	require.NoError(t, err)
	f.settle(t)
	v, err = f.svc.GetRun(ctx, "lea", v.State.Run.ID)
	require.NoError(t, err)
	cid := childOf(t, v, "call")

	_, err = f.svc.CancelRun(ctx, "lea", v.State.Run.ID, "not needed")
	require.NoError(t, err)
	// Step the parent alone and drop the child's wakeup, as a crash
	// between the parent's commit and its post-commit wakes would.
	did, err := f.eng.Step(ctx)
	require.NoError(t, err)
	require.True(t, did)
	p, err := f.svc.GetRun(ctx, "lea", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.RunCanceled, p.State.Run.Status)
	pid, err := engine.ParseID(cid)
	require.NoError(t, err)
	require.NoError(t, f.st.Queries().DeleteWakeup(ctx, pid))
	// A timer an hour out (a wait's timeout) must not hide it from the sweeper.
	require.NoError(t, engine.Wake(ctx, f.st.Queries(), pid))
	require.NoError(t, f.st.Queries().SetWakeup(ctx, db.SetWakeupParams{RunID: pid, DueAt: ts(time.Now().Add(time.Hour))}))
	n, err := f.eng.Sweep(ctx)
	require.NoError(t, err)
	require.Positive(t, n)
	f.settle(t)

	c, err := f.svc.GetRun(ctx, "lea", cid)
	require.NoError(t, err)
	require.Equal(t, engine.RunCanceled, c.State.Run.Status)
	require.Contains(t, string(c.Row.Error), "parent run finished")
}

func TestSubflowRejectedAtStart(t *testing.T) {
	f := setup(t)
	applyYAML(t, f, subflowFixtures)
	ctx := t.Context()

	_, err := f.svc.StartRun(ctx, "lea", "", "p", "loop-a", nil)
	require.Equal(t, resource.ReasonInvalid, code(err))
	require.ErrorContains(t, err, "subflows form a cycle: loop-a → loop-b → loop-a")

	_, err = f.svc.StartRun(ctx, "lea", "", "p", "no-target", nil)
	require.Equal(t, resource.ReasonInvalid, code(err))
	require.ErrorContains(t, err, "spec.nodes.c.with.target")
}
