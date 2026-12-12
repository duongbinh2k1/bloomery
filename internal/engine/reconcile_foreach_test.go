package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

func stories(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"id": "S" + string(rune('1'+i))}
	}
	return out
}

func child(id string, idx int, st NodeStatus) Node {
	n := nd(id, "fan", 1, api.NodeAgent, st)
	n.ItemIndex, n.ParentID = &idx, "f"
	return n
}

func fanRunning(items int) Node {
	n := nd("f", "fan", 1, api.NodeForeach, NodeRunning)
	n.Outputs = map[string]any{"items": stories(items)}
	return n
}

func runWithStories(n int) Run {
	r := run(RunRunning)
	r.Inputs = map[string]any{"stories": stories(n)}
	return r
}

func TestReconcileForeach(t *testing.T) {
	cases := []tcase{
		{name: "spawns one child per item, maxParallel ready", state: RunState{Run: runWithStories(3),
			Nodes: []Node{nd("f", "fan", 1, api.NodeForeach, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "f", NodeRunning)
				require.Len(t, tr.Outputs["items"], 3)
				require.Len(t, d.CreateNodes, 3)
				for i, c := range d.CreateNodes {
					require.Equal(t, "fan", c.Key)
					require.Equal(t, 1, c.Visit)
					require.Equal(t, api.NodeAgent, c.Type)
					require.Equal(t, i, *c.ItemIndex)
					require.Equal(t, "f", c.ParentID)
					require.Equal(t, i >= 2, c.Pending, "child %d", i)
				}
			}},
		{name: "no items succeeds at once", state: RunState{Run: runWithStories(0),
			Nodes: []Node{nd("f", "fan", 1, api.NodeForeach, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "f", NodeSucceeded)
				spawned(t, d, "notify", 1)
			}},
		{name: "items that are not a list fail the node", state: RunState{
			Run:   func() Run { r := run(RunRunning); r.Inputs = map[string]any{"stories": "x"}; return r }(),
			Nodes: []Node{nd("f", "fan", 1, api.NodeForeach, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeExpression, onlyTransition(t, d, "f", NodeFailed).Error.Code)
				runTo(t, d, RunFailed)
			}},
		{name: "a child renders its item and pushes its own branch", state: RunState{Run: runWithStories(2),
			Nodes: []Node{fanRunning(2), child("c0", 0, NodeReady), child("c1", 1, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Len(t, d.EnqueueTasks, 2)
				for i, task := range d.EnqueueTasks {
					agent := task.JobSpec["agent"].(map[string]any)
					require.Contains(t, agent["prompt"], []string{"Story S1 (#0)", "Story S2 (#1)"}[i])
					repo := task.JobSpec["repo"].(map[string]any)
					require.Equal(t, "run/r1", repo["baseRef"])
					require.Equal(t, ChildBranch("run/r1", "fan", 1, i), repo["pushRef"])
					require.Equal(t, int64(i), task.JobSpec["itemIndex"])
				}
			}},
		{name: "a finished child frees a slot for a pending one", state: RunState{Run: runWithStories(3),
			Nodes: []Node{fanRunning(3), child("c0", 0, NodeSucceeded), child("c1", 1, NodeRunning), child("c2", 2, NodePending)},
			Tasks: []Task{{ID: "t1", NodeID: "c1", Status: TaskRunning, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				require.Len(t, d.Transitions, 1)
				onlyTransition(t, d, "c2", NodeReady)
			}},
		{name: "all children done enqueues integrate with branches in item order", state: RunState{Run: runWithStories(2),
			Nodes: []Node{fanRunning(2), child("c1", 1, NodeSucceeded), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				require.Empty(t, d.Transitions)
				require.Len(t, d.EnqueueTasks, 1)
				task := d.EnqueueTasks[0]
				require.Equal(t, TaskKindIntegrate, task.Kind)
				require.Equal(t, "f", task.NodeID)
				in := task.JobSpec["integrate"].(map[string]any)
				require.Equal(t, []any{ChildBranch("run/r1", "fan", 1, 0), ChildBranch("run/r1", "fan", 1, 1)}, in["branches"])
				require.Equal(t, "fail", in["onConflict"])
				require.Equal(t, "run/r1", task.JobSpec["repo"].(map[string]any)["pushRef"])
				require.Equal(t, api.DefaultRunnerPool, task.Pool)
				require.Equal(t, map[string]any{"pool": "default", "labels": []any{}}, task.JobSpec["runner"])
			}},
		{name: "integrate without verify runs no checks and no sandbox", state: RunState{Run: runWithStories(1),
			Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				require.NotContains(t, task.JobSpec, "verify")
				require.NotContains(t, task.JobSpec, "sandbox")
				require.Zero(t, task.ReqIsolation)
			}},
		{name: "integrate.verify checks the merged commit in the children's sandbox", snap: verifiedFan(),
			state: RunState{Run: runWithStories(1), Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				require.Equal(t, map[string]any{"enabled": true, "maxFixRounds": int64(0), "checks": []any{"lint"},
					"commands": map[string]any{"test": "make test"}}, task.JobSpec["verify"])
				sbx := task.JobSpec["sandbox"].(map[string]any)
				require.Equal(t, "py", sbx["template"])
				require.Equal(t, "container", sbx["minIsolation"])
				require.Equal(t, sandbox.IsolationContainer.Rank(), task.ReqIsolation)
				require.Equal(t, "seed", task.JobSpec["dataPlan"].(map[string]any)["name"])
				require.Equal(t, []any{}, task.JobSpec["produces"], "the merged commit produces no artifacts")
			}},
		{name: "policy verify.afterIntegrate turns it on", snap: func(s *Snapshot) {
			verifiedFan()(s)
			fan := s.Spec.Nodes["fan"]
			fan.Integrate = nil
			withNode("fan", fan)(s)
			s.PolicyLayers = append(s.PolicyLayers, policy.Layer{Name: "unit", Body: api.PolicyBody{
				Mandatory: map[string]any{"verify": map[string]any{"afterIntegrate": true, "requiredChecks": []any{"lint"}}}}})
		},
			state: RunState{Run: runWithStories(1), Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, true, d.EnqueueTasks[0].JobSpec["verify"].(map[string]any)["enabled"])
			}},
		{name: "agentFix: the template's agent resolves conflicts under the foreach's policy", snap: func(s *Snapshot) {
			verifiedFan()(s)
			fan := s.Spec.Nodes["fan"]
			fan.Integrate = &api.Integrate{OnConflict: api.OnConflictAgentFix}
			withNode("fan", fan)(s)
			s.Verify = &api.ProjectVerify{ProtectedPaths: []string{"ci/**"}}
			s.CheckRules = map[string]string{"go-service": "sha256:aa"}
			s.Holdouts = map[string]api.Holdout{"qa": {Digest: "sha256:cc", Run: "true"}}
			s.PolicyLayers = append(s.PolicyLayers, policy.Layer{Name: "unit", Body: api.PolicyBody{
				Mandatory: map[string]any{"budget": map[string]any{"runUsdMax": 5.0}}}})
		},
			state: RunState{Run: runWithStories(1), Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				agent := task.JobSpec["agent"].(map[string]any)
				require.Equal(t, ConflictFixPrompt, agent["prompt"], "a fixed prompt, covered by the JobSpec digest")
				require.Equal(t, "mock", agent["harness"])
				require.Equal(t, "mock", task.ReqHarness, "only a runner with the harness may lease it")
				require.Equal(t, api.OnConflictAgentFix, task.JobSpec["integrate"].(map[string]any)["onConflict"])
				v := task.JobSpec["verify"].(map[string]any)
				require.Equal(t, false, v["enabled"], "verify stays off unless asked")
				require.Equal(t, []any{"ci/**"}, v["protectedPaths"])
				require.Equal(t, []any{map[string]any{"pack": "go-service", "digest": "sha256:aa"}}, v["rules"], "the merge is checked with the packs' rules")
				require.NotContains(t, v, "holdouts", "holdouts check an agent's commit, not a merge")
				require.Equal(t, ProtectedChangeFail, v["onProtectedChange"], "a merge has no review step")
				require.Equal(t, map[string]any{"maxUsd": 5.0}, task.JobSpec["budget"])
				require.Equal(t, "py", task.JobSpec["sandbox"].(map[string]any)["template"])
			}},
		{name: "agentFix with the budget spent tells the runner so", snap: func(s *Snapshot) {
			fan := s.Spec.Nodes["fan"]
			fan.Integrate = &api.Integrate{OnConflict: api.OnConflictAgentFix}
			withNode("fan", fan)(s)
			s.PolicyLayers = append(s.PolicyLayers, policy.Layer{Name: "unit", Body: api.PolicyBody{
				Mandatory: map[string]any{"budget": map[string]any{"runUsdMax": 1.0}}}})
		},
			state: func() RunState {
				st := RunState{Run: runWithStories(1), Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}}
				st.Run.CostUSD = 1.5
				return st
			}(),
			check: func(t *testing.T, d Decision) {
				require.Equal(t, map[string]any{"maxUsd": 0.0}, d.EnqueueTasks[0].JobSpec["budget"])
				require.Empty(t, d.Transitions, "the foreach is not blocked midway")
			}},
		{name: "agentFix refused by policy fails the foreach", snap: func(s *Snapshot) {
			fan := s.Spec.Nodes["fan"]
			fan.Integrate = &api.Integrate{OnConflict: api.OnConflictAgentFix}
			withNode("fan", fan)(s)
			s.PolicyLayers = append(s.PolicyLayers, policy.Layer{Name: "unit", Body: api.PolicyBody{
				Mandatory: map[string]any{"agent": map[string]any{"allowedHarnesses": []any{"claude-code"}}}}})
		},
			state: RunState{Run: runWithStories(1), Nodes: []Node{fanRunning(1), child("c0", 0, NodeSucceeded)}},
			check: func(t *testing.T, d Decision) {
				require.Empty(t, d.EnqueueTasks)
				require.Contains(t, onlyTransition(t, d, "f", NodeFailed).Error.Message, "agent.allowedHarnesses")
			}},
		{name: "integrated: foreach succeeds with the children's outputs", state: RunState{Run: runWithStories(2),
			Nodes: []Node{fanRunning(2),
				func() Node { c := child("c0", 0, NodeSucceeded); c.Outputs = map[string]any{"ok": true}; return c }(),
				child("c1", 1, NodeSucceeded)},
			Tasks: []Task{{ID: "ti", NodeID: "f", Kind: TaskKindIntegrate, Status: TaskSucceeded, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "f", NodeSucceeded)
				require.Equal(t, []any{map[string]any{"ok": true}, map[string]any{}}, tr.Outputs["results"])
				spawned(t, d, "notify", 1)
			}},
		{name: "a merge conflict fails the foreach and the run", state: RunState{Run: runWithStories(2),
			Nodes: []Node{fanRunning(2), child("c0", 0, NodeSucceeded), child("c1", 1, NodeSucceeded)},
			Tasks: []Task{{ID: "ti", NodeID: "f", Kind: TaskKindIntegrate, Status: TaskFailed, Attempt: 1,
				Error: &Error{Code: ErrCodeMergeConflict, Message: "conflicting files: a.go"}}}},
			check: func(t *testing.T, d Decision) {
				e := onlyTransition(t, d, "f", NodeFailed).Error
				require.Equal(t, ErrCodeMergeConflict, e.Code)
				require.Contains(t, e.Message, "a.go")
				require.Equal(t, ErrCodeMergeConflict, runTo(t, d, RunFailed).Code)
			}},
		{name: "a failed child fails the run and cancels its siblings", state: RunState{Run: runWithStories(2),
			Nodes: []Node{fanRunning(2), child("c0", 0, NodeRunning), child("c1", 1, NodeRunning)},
			Tasks: []Task{{ID: "t0", NodeID: "c0", Status: TaskFailed, Attempt: 1, Error: &Error{Message: "boom"}},
				{ID: "t1", NodeID: "c1", Status: TaskRunning, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				runTo(t, d, RunFailed)
				onlyTransition(t, d, "c1", NodeCanceled)
				onlyTransition(t, d, "f", NodeCanceled)
				require.Equal(t, []string{"t1"}, d.CancelTasks)
			}},
		{name: "children do not shadow the foreach in nodes[]", snap: withNode("check",
			api.Node{Type: api.NodeGate, When: "nodes['fan'].status == 'succeeded'", Then: "notify", Else: "notify"}),
			state: RunState{Run: runWithStories(1), Nodes: []Node{
				func() Node { n := fanRunning(1); n.Status = NodeSucceeded; return n }(),
				child("c0", 0, NodeSucceeded), nd("g", "check", 1, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, true, onlyTransition(t, d, "g", NodeSucceeded).Outputs["result"])
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := testSnapshot()
			if tc.snap != nil {
				tc.snap(&snap)
			}
			now := tc.now
			if now.IsZero() {
				now = t0.Add(time.Hour)
			}
			tc.check(t, reconcile(t, snap, tc.state, now))
		})
	}
}

// verifiedFan turns on integrate.verify for the fan foreach, whose
// children run in the py sandbox with the seed data plan, with lint
// required.
func verifiedFan() func(*Snapshot) {
	return func(s *Snapshot) {
		fan := s.Spec.Nodes["fan"]
		tmpl := *fan.Template
		tmpl.Sandbox, tmpl.DataPlan, tmpl.Produces = "py", "seed", []string{"docs/story.md"}
		fan.Template, fan.Integrate = &tmpl, &api.Integrate{Verify: true}
		withNode("fan", fan)(s)
		s.PolicyLayers = append(s.PolicyLayers, policy.Layer{Name: "unit", Body: api.PolicyBody{
			Mandatory: map[string]any{"verify": map[string]any{"requiredChecks": []any{"lint"}}}}})
	}
}
