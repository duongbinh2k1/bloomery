package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ADR 0035: a CI result counts only for the run branch's head commit, and
// failOn fails the wait.
func TestWaitForCI(t *testing.T) {
	ci := withNode("open", api.Node{Type: api.NodeWait, Signal: "ci.pipeline.succeeded",
		FailOn: []string{"ci.pipeline.failed"}, Next: "check"})
	wait := nd("o", "open", 1, api.NodeWait, NodeWaitingSignal)
	pushed := func(id, commit, branch string, at time.Duration) Task {
		return Task{ID: id, NodeID: "n1", Status: TaskSucceeded, Commit: commit, Branch: branch, FinishedAt: t0.Add(at)}
	}
	tasks := []Task{
		pushed("t1", "c1", "run/r1", time.Minute),
		pushed("t3", "c3", "run/r1/fan-1-0", 5*time.Minute), // a foreach child's branch
		pushed("t2", "c2", "run/r1", 3*time.Minute),
		{ID: "t4", NodeID: "n1", Status: TaskFailed, Commit: "c4", Branch: "run/r1", FinishedAt: t0.Add(9 * time.Minute)},
	}
	sig := func(id, name, sha string) Signal {
		p := map[string]any{"sha": sha, "name": "test", "url": "https://ci.example/1"}
		if sha == "" {
			p = nil
		}
		return Signal{ID: id, Name: name, Payload: p}
	}
	for _, tc := range []struct {
		name    string
		signals []Signal
		tasks   []Task
		check   func(t *testing.T, d Decision)
	}{
		{name: "a result for an earlier push is not taken", tasks: tasks,
			signals: []Signal{sig("s1", "ci.pipeline.succeeded", "c1")},
			check:   func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "the head commit's result continues the run", tasks: tasks,
			signals: []Signal{sig("s1", "ci.pipeline.succeeded", "c1"), sig("s2", "ci.pipeline.succeeded", "c2")},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "o", NodeSucceeded)
				require.Equal(t, []SignalConsumption{{SignalID: "s2", NodeID: "o"}}, d.ConsumeSignals)
			}},
		{name: "a failed CI for the head fails the wait", tasks: tasks,
			signals: []Signal{sig("s1", "ci.pipeline.failed", "c1"), sig("s2", "ci.pipeline.failed", "c2")},
			check: func(t *testing.T, d Decision) {
				e := onlyTransition(t, d, "o", NodeFailed).Error
				require.Equal(t, ErrCodeSignalFailed, e.Code)
				require.Equal(t, "received ci.pipeline.failed (test): https://ci.example/1", e.Message)
				require.Equal(t, []SignalConsumption{{SignalID: "s2", NodeID: "o"}}, d.ConsumeSignals)
			}},
		{name: "a signal sent by hand has no sha and counts", tasks: tasks,
			signals: []Signal{sig("s1", "ci.pipeline.succeeded", "")},
			check:   func(t *testing.T, d Decision) { onlyTransition(t, d, "o", NodeSucceeded) }},
		{name: "before any push the head is the base commit",
			signals: []Signal{sig("s1", "ci.pipeline.succeeded", "c1"), sig("s2", "ci.pipeline.succeeded", "abc123")},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, []SignalConsumption{{SignalID: "s2", NodeID: "o"}}, d.ConsumeSignals)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			ci(&snap)
			tc.check(t, reconcile(t, snap, RunState{Run: run(RunRunning), Nodes: []Node{wait}, Tasks: tc.tasks, Signals: tc.signals}, t0.Add(time.Hour)))
		})
	}
}

func TestOtherSignalsIgnoreTheCommit(t *testing.T) {
	// Only ci.* signals are tied to the head; a deployment may name any sha.
	snap := testSnapshot()
	st := RunState{Run: run(RunRunning), Nodes: []Node{nd("n3", "deployed", 1, api.NodeWait, NodeWaitingSignal)},
		Signals: []Signal{{ID: "s1", Name: "deployed", Payload: map[string]any{"env": "prod", "sha": "elsewhere"}}}}
	onlyTransition(t, reconcile(t, snap, st, t0), "n3", NodeSucceeded)
}

func TestRunCommitInExpressions(t *testing.T) {
	snap := testSnapshot()
	withNode("check", api.Node{Type: api.NodeGate, When: `run.commit == "c2"`, Then: "notify", Else: "build"})(&snap)
	st := RunState{Run: run(RunRunning), Nodes: []Node{nd("g", "check", 1, api.NodeGate, NodeReady)},
		Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Commit: "c2", Branch: "run/r1", FinishedAt: t0}}}
	d := reconcile(t, snap, st, t0)
	require.Equal(t, true, onlyTransition(t, d, "g", NodeSucceeded).Outputs["result"])
}
