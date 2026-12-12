package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ADR 0046: a gate routes on what a node's latest succeeded task changed.
func TestReconcileGateOnChanges(t *testing.T) {
	route := withNode("check", api.Node{Type: api.NodeGate, When: "touches(nodes['design'].changes, 'core/ledger/**')",
		Then: "review", Else: "notify"})
	state := func(tasks ...Task) RunState {
		return RunState{Run: run(RunRunning), Tasks: tasks,
			Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeSucceeded), nd("g", "check", 1, api.NodeGate, NodeReady)}}
	}
	ledger := &evidence.Changes{Files: []string{"core/ledger/post.go"}, FileCount: 1, Added: 4}
	docs := &evidence.Changes{Files: []string{"docs/a.md"}, FileCount: 1, Added: 1}
	for name, tc := range map[string]struct {
		tasks []Task
		want  bool
	}{
		"the change touches the glob": {[]Task{{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Changes: ledger}}, true},
		"it does not":                 {[]Task{{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Changes: docs}}, false},
		"the latest succeeded task counts": {[]Task{
			{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Changes: ledger},
			{ID: "t2", NodeID: "n1", Status: TaskSucceeded, Changes: docs}}, false},
		"a failed task's changes do not": {[]Task{
			{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Changes: docs},
			{ID: "t2", NodeID: "n1", Status: TaskFailed, Changes: ledger}}, false},
		"no task: nothing changed": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			snap := testSnapshot()
			route(&snap)
			d := reconcile(t, snap, state(tc.tasks...), t0.Add(time.Hour))
			require.Equal(t, tc.want, onlyTransition(t, d, "g", NodeSucceeded).Outputs["result"])
		})
	}
}
