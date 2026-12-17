package engine

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testSnapshot is a workflow covering every v0.1 node type:
//
//	design(agent) → review(human, reject→design ×2) → deployed(wait 1h)
//	→ check(gate size>3) → notify(action) | build(script, loop back to check ≤3)
func testSnapshot() Snapshot {
	return Snapshot{
		Project: "core-gl", Workflow: "wf", WorkflowGeneration: 1,
		Spec: api.WorkflowSpec{
			Start: "design",
			Nodes: map[string]api.Node{
				"design": {Type: api.NodeAgent, Agent: "default", Prompt: "Build ${{ inputs.title }}. ${{ feedback }}", Next: "review"},
				"review": {Type: api.NodeHuman, Approvers: &api.Approvers{Role: "lead", Count: 1},
					OnReject: &api.OnReject{Goto: "design", MaxRejects: 2}, Next: "deployed"},
				"deployed": {Type: api.NodeWait, Signal: "deployed", Match: `signal.payload.env == "prod"`, Timeout: "1h", Next: "check"},
				"check":    {Type: api.NodeGate, When: "inputs.size > 3", Then: "notify", Else: "build", MaxVisits: 3},
				"build":    {Type: api.NodeScript, Run: "make ${{ inputs.title }}", Next: "check"},
				"notify":   {Type: api.NodeAction, Action: "chat.post", With: map[string]any{"text": "done ${{ run.id }}", "n": float64(1)}},
				"fan": {Type: api.NodeForeach, Items: "inputs.stories", MaxParallel: 2, Next: "notify",
					Template: &api.Node{Type: api.NodeAgent, Agent: "default", Prompt: "Story ${{ item.id }} (#${{ index }})"}},
				"later":    {Type: "teleport"},
				"pair":     {Type: api.NodeHuman, Approvers: &api.Approvers{Role: "lead", Count: 2}},
				"strict":   {Type: api.NodeHuman},
				"open":     {Type: api.NodeWait, Signal: "go"},
				"bad-gate": {Type: api.NodeGate, When: "inputs.missing > 1", Then: "notify", Else: "notify"},
				"loose": {Type: api.NodeAgent, Prompt: "x",
					Policy: &api.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 100}}}},
			},
		},
		PolicyLayers: []policy.Layer{{Name: "org", Body: api.PolicyBody{Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 50}}}}},
		Policy:       PolicyValues{Values: map[string]any{}},
		BaseCommit:   "abc123",
		Repo:         RepoSnapshot{Provider: "local", URL: "./repo.git", DefaultBranch: "main"},
		AgentProfiles: map[string]api.AgentProfileSpec{
			"default": {Harness: "mock", Model: "m1", MaxTurns: 80, AllowedTools: []string{"Read", "Edit", "Bash"}},
		},
		SandboxTemplates: map[string]api.SandboxTemplateSpec{"py": {Image: "python:3.12", Isolation: "container", CPU: 2}},
		DataPlans:        map[string]api.DataPlanSpec{"seed": {Mode: "seed", Seed: &api.SeedData{Image: "postgres:16"}}},
		Verify:           &api.ProjectVerify{Commands: map[string]string{"test": "make test"}},
	}
}

// withPolicy adds an org layer of mandatory values to the test snapshot.
func withPolicy(mandatory map[string]any) func(*Snapshot) {
	return func(s *Snapshot) {
		s.PolicyLayers = []policy.Layer{{Name: "org", Body: api.PolicyBody{Mandatory: mandatory}}}
	}
}

// withNode replaces one node of the test workflow.
func withNode(key string, n api.Node) func(*Snapshot) {
	return func(s *Snapshot) {
		nodes := maps.Clone(s.Spec.Nodes)
		nodes[key] = n
		s.Spec.Nodes = nodes
	}
}

// withContext sets the design node's context.
func withContext(c *api.NodeContext) func(*Snapshot) {
	return func(s *Snapshot) {
		n := s.Spec.Nodes["design"]
		n.Context = c
		withNode("design", n)(s)
	}
}

func run(status RunStatus) Run {
	return Run{ID: "r1", Status: status, Inputs: map[string]any{"title": "api", "size": int64(5), "blank": " "},
		TriggeredBy: "alice", Branch: "run/r1", Version: 3}
}

func nd(id, key string, visit int, typ string, st NodeStatus) Node {
	n := Node{ID: id, Key: key, Visit: visit, Type: typ, Status: st, TriggeredBy: "alice",
		ReadyAt: t0.Add(time.Duration(visit) * time.Minute), Version: 2}
	if st != NodeReady && st != NodePending {
		started := n.ReadyAt
		n.StartedAt = &started
	}
	return n
}

func reconcile(t *testing.T, snap Snapshot, st RunState, now time.Time) Decision {
	t.Helper()
	r, err := NewReconciler()
	require.NoError(t, err)
	d, err := r.Reconcile(snap, st, now)
	require.NoError(t, err)
	again, err := r.Reconcile(snap, st, now)
	require.NoError(t, err)
	require.Equal(t, d, again, "Reconcile must be deterministic")
	return d
}

func onlyTransition(t *testing.T, d Decision, nodeID string, to NodeStatus) NodeTransition {
	t.Helper()
	for _, tr := range d.Transitions {
		if tr.NodeID == nodeID {
			require.Equal(t, to, tr.To)
			return tr
		}
	}
	t.Fatalf("no transition for node %s in %+v", nodeID, d.Transitions)
	return NodeTransition{}
}

func runTo(t *testing.T, d Decision, to RunStatus) *Error {
	t.Helper()
	require.NotNil(t, d.RunTransition)
	require.Equal(t, to, d.RunTransition.To)
	require.Equal(t, int64(3), d.RunTransition.Version)
	return d.RunTransition.Error
}

func spawned(t *testing.T, d Decision, key string, visit int) NodeSpawn {
	t.Helper()
	require.Len(t, d.CreateNodes, 1)
	require.Equal(t, key, d.CreateNodes[0].Key)
	require.Equal(t, visit, d.CreateNodes[0].Visit)
	return d.CreateNodes[0]
}

type tcase struct {
	name  string
	snap  func(*Snapshot)
	state RunState
	now   time.Time
	check func(t *testing.T, d Decision)
}

func TestReconcile(t *testing.T) {
	agentRunning := nd("n1", "design", 1, api.NodeAgent, NodeRunning)
	review := nd("n2", "review", 1, api.NodeHuman, NodeWaitingApproval)
	wait := nd("n3", "deployed", 1, api.NodeWait, NodeWaitingSignal)
	doneDesign := nd("n1", "design", 1, api.NodeAgent, NodeSucceeded)

	cases := []tcase{
		{name: "pending run starts and spawns start node", state: RunState{Run: run(RunPending)},
			check: func(t *testing.T, d Decision) {
				runTo(t, d, RunRunning)
				s := spawned(t, d, "design", 1)
				require.Equal(t, "alice", s.TriggeredBy)
				require.Equal(t, api.NodeAgent, s.Type)
				require.Equal(t, EventRunStarted, d.Events[0].Type)
			}},
		{name: "terminal run does nothing", state: RunState{Run: run(RunSucceeded), Nodes: []Node{doneDesign}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()); require.Nil(t, d.WakeAt) }},
		{name: "canceled run does nothing", state: RunState{Run: run(RunCanceled)},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "cancel request cancels nodes and tasks",
			state: RunState{Run: func() Run { r := run(RunRunning); r.CancelRequested = true; r.CancelReason = "stop"; return r }(),
				Nodes: []Node{agentRunning}, Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskLeased, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				e := runTo(t, d, RunCanceled)
				require.Equal(t, "stop", e.Message)
				onlyTransition(t, d, "n1", NodeCanceled)
				require.Equal(t, []string{"t1"}, d.CancelTasks)
			}},
		{name: "running run without nodes respawns start", state: RunState{Run: run(RunRunning)},
			check: func(t *testing.T, d Decision) { spawned(t, d, "design", 1); require.Nil(t, d.RunTransition) }},
		{name: "no active nodes completes the run", state: RunState{Run: run(RunRunning), Nodes: []Node{doneDesign}},
			check: func(t *testing.T, d Decision) {
				require.Nil(t, runTo(t, d, RunSucceeded))
				require.Equal(t, EventRunCompleted, d.Events[len(d.Events)-1].Type)
			}},
		{name: "agent ready enqueues a task", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeRunning)
				require.True(t, tr.Start)
				require.Equal(t, int64(2), tr.Version)
				require.Len(t, d.EnqueueTasks, 1)
				task := d.EnqueueTasks[0]
				require.Equal(t, "r1/n1/1", task.IdempotencyKey)
				require.Equal(t, TaskKindAgent, task.Kind)
				agent := task.JobSpec["agent"].(map[string]any)
				require.Equal(t, "Build api. ", agent["prompt"])
				require.EqualValues(t, 50, task.JobSpec["policy"].(map[string]any)["agent.maxTurns"])
				require.EqualValues(t, 50, agent["maxTurns"], "profile 80 capped by the policy ceiling")
				require.Equal(t, "mock", agent["harness"])
				require.Equal(t, "mock", task.ReqHarness)
				require.Equal(t, 1, task.ReqIsolation, "process by default")
				require.Equal(t, map[string]any{"provider": "local", "url": "./repo.git", "defaultBranch": "main",
					"baseCommit": "abc123", "baseRef": "run/r1", "pushRef": "run/r1", "onBaseMoved": "ignore"}, task.JobSpec["repo"])
				require.Equal(t, map[string]any{"taskMinutes": int64(DefaultTaskMinutes)}, task.JobSpec["timeouts"])
				require.Equal(t, map[string]any{"mode": "none"}, task.JobSpec["dataPlan"])
				require.Equal(t, false, task.JobSpec["verify"].(map[string]any)["enabled"])
				require.Equal(t, map[string]any{"test": "make test"}, task.JobSpec["verify"].(map[string]any)["commands"])
				require.NotContains(t, task.JobSpec["verify"], "rules", "no pack ships check rules")
				require.NotContains(t, task.JobSpec["verify"], "freshSandbox", "off unless policy asks")
				require.NotContains(t, task.JobSpec, "taskId", "Apply assigns the task id")
			}},
		{name: "agent profile meets the policy",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{
					"agent":   map[string]any{"allowedTools": []any{"Read", "Bash", "Grep"}, "allowedHarnesses": []any{"mock"}},
					"sandbox": map[string]any{"minIsolation": "process", "egressAllow": []any{"git:443"}},
					"verify":  map[string]any{"required": true, "freshSandbox": true}, "evidence": map[string]any{"required": true},
					"task": map[string]any{"timeoutMinutes": 10},
				})(s)
				withNode("design", api.Node{Type: api.NodeAgent, Agent: "default", Prompt: "x", Sandbox: "py", DataPlan: "seed", Next: "review",
					Produces: []string{"design", "docs/notes.md"}})(s)
				s.ArtifactTypes = map[string]api.ArtifactType{"design": {Name: "design", Path: "docs/design.md",
					Schema: &api.ArtifactSchema{RequiredHeadings: []string{"Context"}}}}
				s.Verify = &api.ProjectVerify{Commands: map[string]string{"test": "make test"}, ProtectedPaths: []string{"tests/**"}}
				s.CheckRules = map[string]string{"web": "sha256:bb", "go-service": "sha256:aa"}
				s.Holdouts = map[string]api.Holdout{"qa": {Digest: "sha256:cc", Run: "sh $BLOOMERY_HOLDOUT/run.sh"}}
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				task := d.EnqueueTasks[0]
				agent := task.JobSpec["agent"].(map[string]any)
				require.Equal(t, []any{"Read", "Bash"}, agent["allowedTools"], "profile tools ∩ policy tools")
				require.EqualValues(t, 80, agent["maxTurns"], "no ceiling: the profile value")
				sbx := task.JobSpec["sandbox"].(map[string]any)
				require.Equal(t, "container", sbx["minIsolation"], "the template asks for more than the policy")
				require.Equal(t, []any{"git:443"}, sbx["egressAllow"])
				require.Equal(t, "python:3.12", sbx["image"])
				require.Equal(t, 2, task.ReqIsolation)
				require.Equal(t, "seed", task.JobSpec["dataPlan"].(map[string]any)["mode"])
				require.Equal(t, true, task.JobSpec["verify"].(map[string]any)["enabled"])
				require.Equal(t, []any{map[string]any{"pack": "go-service", "digest": "sha256:aa"}, map[string]any{"pack": "web", "digest": "sha256:bb"}},
					task.JobSpec["verify"].(map[string]any)["rules"], "the packs' check rules, sorted by pack")
				require.Equal(t, true, task.JobSpec["verify"].(map[string]any)["freshSandbox"])
				require.Equal(t, []any{map[string]any{"pack": "qa", "digest": "sha256:cc", "run": "sh $BLOOMERY_HOLDOUT/run.sh"}},
					task.JobSpec["verify"].(map[string]any)["holdouts"], "the packs' holdouts")
				require.Equal(t, []any{"tests/**"}, task.JobSpec["verify"].(map[string]any)["protectedPaths"])
				require.Equal(t, map[string]any{"required": true}, task.JobSpec["evidence"])
				require.EqualValues(t, 10, task.JobSpec["timeouts"].(map[string]any)["taskMinutes"])
				require.Equal(t, []any{
					map[string]any{"type": "design", "path": "docs/design.md", // a pack artifact type
						"schema": map[string]any{"requiredHeadings": []any{"Context"}}},
					map[string]any{"type": "docs/notes.md", "path": "docs/notes.md"}, // a plain path
				}, task.JobSpec["produces"])
			}},
		{name: "skills meet skills.required, maxActive and maxRiskTier",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"skills": map[string]any{"required": []any{"secure"}, "maxActive": 2, "maxRiskTier": 1}})(s)
				p := s.AgentProfiles["default"]
				p.Skills = []string{"secure", "api"}
				s.AgentProfiles["default"] = p
				s.Skills = map[string]api.FrozenSkill{"secure": {Digest: "sha256:a", RiskTier: 0}, "api": {Digest: "sha256:b", RiskTier: 1}}
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, []any{map[string]any{"name": "secure", "digest": "sha256:a"}, map[string]any{"name": "api", "digest": "sha256:b"}},
					d.EnqueueTasks[0].JobSpec["agent"].(map[string]any)["skills"])
			}},
		{name: "profile misses a required skill",
			snap:  withPolicy(map[string]any{"skills": map[string]any{"required": []any{"secure"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `does not load skill "secure" required by skills.required`)
			}},
		{name: "too many skills",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"skills": map[string]any{"maxActive": 1}})(s)
				p := s.AgentProfiles["default"]
				p.Skills = []string{"a", "b"}
				s.AgentProfiles["default"] = p
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, "loads 2 skills, more than skills.maxActive 1")
			}},
		{name: "skill above the risk ceiling",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"skills": map[string]any{"maxRiskTier": 1}})(s)
				p := s.AgentProfiles["default"]
				p.Skills = []string{"net"}
				s.AgentProfiles["default"] = p
				s.Skills = map[string]api.FrozenSkill{"net": {Digest: "sha256:c", RiskTier: 2}}
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `skill "net" of agent profile "default" has risk tier 2, above skills.maxRiskTier 1`)
			}},
		{name: "knowledge queries are rendered into the JobSpec",
			snap: withContext(&api.NodeContext{Knowledge: []api.KnowledgeQuery{
				{Query: "  standards for ${{ inputs.title }} ", Sources: []string{"adrs"}, K: 3},
				{Query: "glossary"},
			}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, map[string]any{"queries": []any{
					map[string]any{"query": "standards for api", "sources": []any{"adrs"}, "k": int64(3)},
					map[string]any{"query": "glossary", "sources": []any{}, "k": int64(api.DefaultKnowledgePassages)},
				}}, d.EnqueueTasks[0].JobSpec["knowledge"])
			}},
		{name: "knowledge.required reads its sources whole before the node's queries",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"knowledge": map[string]any{"required": []any{"org-lessons", "lessons"}}})(s)
				withContext(&api.NodeContext{Knowledge: []api.KnowledgeQuery{{Query: "glossary"}, {All: true, Sources: []string{"adrs"}}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, map[string]any{"queries": []any{
					map[string]any{"all": true, "sources": []any{"lessons", "org-lessons"}},
					map[string]any{"query": "glossary", "sources": []any{}, "k": int64(api.DefaultKnowledgePassages)},
					map[string]any{"all": true, "sources": []any{"adrs"}},
				}}, d.EnqueueTasks[0].JobSpec["knowledge"])
			}},
		{name: "knowledge.required reaches nodes without a context",
			snap:  withPolicy(map[string]any{"knowledge": map[string]any{"required": []any{"lessons"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, map[string]any{"queries": []any{map[string]any{"all": true, "sources": []any{"lessons"}}}},
					d.EnqueueTasks[0].JobSpec["knowledge"])
			}},
		{name: "knowledge.required outside knowledge.allowedSources",
			snap:  withPolicy(map[string]any{"knowledge": map[string]any{"required": []any{"lessons"}, "allowedSources": []any{"adrs"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `knowledge source "lessons" is not in knowledge.allowedSources`)
			}},
		{name: "no knowledge queries, no knowledge section",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.NotContains(t, d.EnqueueTasks[0].JobSpec, "knowledge", "JobSpecs of other nodes are unchanged")
			}},
		{name: "knowledge source outside knowledge.allowedSources",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"knowledge": map[string]any{"allowedSources": []any{"adrs"}}})(s)
				withContext(&api.NodeContext{Knowledge: []api.KnowledgeQuery{{Query: "pay", Sources: []string{"hr"}}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `knowledge source "hr" is not in knowledge.allowedSources`)
				require.Empty(t, d.EnqueueTasks)
			}},
		{name: "protected paths from policy join the project's, with review roles",
			snap: func(s *Snapshot) {
				s.Verify = &api.ProjectVerify{ProtectedPaths: []string{"tests/**"}}
				s.PolicyLayers = []policy.Layer{
					{Name: "org", Body: api.PolicyBody{Mandatory: map[string]any{"verify": map[string]any{
						"protectedPaths": []any{".golangci.yml"}, "protectedReviewRoles": []any{"SA"}}}}},
					{Name: "project", Body: api.PolicyBody{Defaults: map[string]any{"verify": map[string]any{
						"onProtectedChange": "review", "protectedReviewRoles": []any{"Security"}}}}},
				}
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				v := d.EnqueueTasks[0].JobSpec["verify"].(map[string]any)
				require.Equal(t, []any{".golangci.yml", "tests/**"}, v["protectedPaths"])
				require.Equal(t, "review", v["onProtectedChange"])
				require.Equal(t, []any{"SA", "Security"}, v["reviewRoles"], "every role from every layer must approve")
			}},
		{name: "policy scan.onBaseSecret reaches the runner",
			snap:  withPolicy(map[string]any{"scan": map[string]any{"onBaseSecret": "fail"}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				sc := d.EnqueueTasks[0].JobSpec["scan"].(map[string]any)
				require.Equal(t, "fail", sc["onBaseSecret"])
				require.Equal(t, []any{}, sc["secretAllow"])
			}},
		{name: "no scan.onBaseSecret leaves the runner's default",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.NotContains(t, d.EnqueueTasks[0].JobSpec["scan"], "onBaseSecret")
			}},
		{name: "review without a role fails closed",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"verify": map[string]any{"protectedPaths": []any{"ci/**"}, "onProtectedChange": "review"}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				v := d.EnqueueTasks[0].JobSpec["verify"].(map[string]any)
				require.Equal(t, "fail", v["onProtectedChange"], "nobody could approve")
				require.Equal(t, []any{}, v["reviewRoles"])
			}},
		{name: "untrusted inputs are wrapped in the prompt and flagged for the runner",
			snap:  func(s *Snapshot) { s.Source, s.UntrustedInputs = api.RunSourceIssue, []string{"title"} },
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				a := d.EnqueueTasks[0].JobSpec["agent"].(map[string]any)
				require.Equal(t, "Build \n<untrusted-input name=\"title\" source=\"issue\">\napi\n</untrusted-input>\n. ", a["prompt"])
				require.Equal(t, true, a["untrustedInput"])
			}},
		{name: "a prompt without untrusted inputs is not flagged",
			snap:  func(s *Snapshot) { s.Source, s.UntrustedInputs = api.RunSourceIssue, []string{"details"} },
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				a := d.EnqueueTasks[0].JobSpec["agent"].(map[string]any)
				require.Equal(t, "Build api. ", a["prompt"])
				require.NotContains(t, a, "untrustedInput")
			}},
		{name: "a script command reading an untrusted input fails the node",
			snap:  func(s *Snapshot) { s.Source, s.UntrustedInputs = api.RunSourceTracker, []string{"title"} },
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n5", NodeFailed)
				require.Equal(t, ErrCodeUntrustedInScript, tr.Error.Code)
				require.Contains(t, tr.Error.Message, "inputs title")
				require.Contains(t, tr.Error.Message, "tracker")
				require.Empty(t, d.EnqueueTasks)
			}},
		{name: "unplaced tasks run in the default pool",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				require.Equal(t, api.DefaultRunnerPool, task.Pool)
				require.Empty(t, task.ReqLabels)
				require.Equal(t, map[string]any{"pool": "default", "labels": []any{}}, task.JobSpec["runner"])
			}},
		{name: "the node's pool overrides the project's; labels add up with the policy's",
			snap: func(s *Snapshot) {
				s.RunsOn = &api.RunsOn{Pool: "eu", Labels: []string{"linux"}}
				n := s.Spec.Nodes["build"]
				n.RunsOn = &api.RunsOn{Pool: "eu-gpu", Labels: []string{"gpu", "linux"}}
				s.Spec.Nodes["build"] = n
				withPolicy(map[string]any{"runner": map[string]any{"requiredLabels": []any{"fips"}, "allowedPools": []any{"eu", "eu-gpu"}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				require.Equal(t, "eu-gpu", task.Pool)
				require.Equal(t, []string{"fips", "gpu", "linux"}, task.ReqLabels)
				require.Equal(t, map[string]any{"pool": "eu-gpu", "labels": []any{"fips", "gpu", "linux"}}, task.JobSpec["runner"])
			}},
		{name: "a pool outside runner.allowedPools fails the node",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"runner": map[string]any{"allowedPools": []any{"eu"}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Equal(t, ErrCodeRunnerPoolNotAllowed, tr.Error.Code)
				require.Contains(t, tr.Error.Message, `"default"`)
				require.Empty(t, d.EnqueueTasks)
			}},
		{name: "action tasks carry no placement",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n6", "notify", 1, api.NodeAction, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.NotContains(t, d.EnqueueTasks[0].JobSpec, "runner")
				require.Empty(t, d.EnqueueTasks[0].Pool, "Apply queues it in the default pool, where the server takes it")
			}},
		{name: "lessons the node allows go into the JobSpec",
			snap: func(s *Snapshot) {
				n := s.Spec.Nodes["design"]
				n.Lessons = &api.NodeLessons{AppliesTo: []string{"project", "unit"}}
				withNode("design", n)(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, map[string]any{"max": int64(api.DefaultNodeLessons), "appliesTo": []any{"project", "unit"}},
					d.EnqueueTasks[0].JobSpec["lessons"])
			}},
		{name: "on-demand knowledge search goes into the JobSpec",
			snap:  withContext(&api.NodeContext{KnowledgeSearch: &api.KnowledgeSearch{Sources: []string{"adrs"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.Equal(t, map[string]any{"search": map[string]any{"sources": []any{"adrs"}, "maxCalls": int64(api.DefaultKnowledgeCalls)}},
					d.EnqueueTasks[0].JobSpec["knowledge"])
			}},
		{name: "knowledge.requirePinned forbids on-demand search",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"knowledge": map[string]any{"requirePinned": true}})(s)
				withContext(&api.NodeContext{KnowledgeSearch: &api.KnowledgeSearch{MaxCalls: 5},
					Knowledge: []api.KnowledgeQuery{{Query: "x"}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, "knowledge.requirePinned forbids context.knowledgeSearch")
			}},
		{name: "knowledge.requirePinned allows pinned queries",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"knowledge": map[string]any{"requirePinned": true}})(s)
				withContext(&api.NodeContext{Knowledge: []api.KnowledgeQuery{{Query: "x"}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeRunning)
				require.NotContains(t, d.EnqueueTasks[0].JobSpec["knowledge"], "search")
			}},
		{name: "on-demand source outside knowledge.allowedSources",
			snap: func(s *Snapshot) {
				withPolicy(map[string]any{"knowledge": map[string]any{"allowedSources": []any{"adrs"}}})(s)
				withContext(&api.NodeContext{KnowledgeSearch: &api.KnowledgeSearch{Sources: []string{"hr"}}})(s)
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `knowledge source "hr" is not in knowledge.allowedSources`)
			}},
		{name: "knowledge query empty after rendering",
			snap:  withContext(&api.NodeContext{Knowledge: []api.KnowledgeQuery{{Query: "${{ inputs.blank }}"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Equal(t, ErrCodeExpression, tr.Error.Code)
				require.Contains(t, tr.Error.Message, "context.knowledge[0].query is empty")
			}},
		{name: "policy forbids the profile's harness",
			snap:  withPolicy(map[string]any{"agent": map[string]any{"allowedHarnesses": []any{"claude-code"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, `harness "mock" of agent profile "default" is not in agent.allowedHarnesses`)
				require.Empty(t, d.EnqueueTasks)
			}},
		{name: "policy forbids the profile's model",
			snap:  withPolicy(map[string]any{"models": map[string]any{"allowed": []any{"m2"}}}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Contains(t, onlyTransition(t, d, "n1", NodeFailed).Error.Message, `model "m1"`)
			}},
		{name: "unknown agent profile fails the node",
			snap:  withNode("design", api.Node{Type: api.NodeAgent, Agent: "ghost", Prompt: "x"}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Contains(t, onlyTransition(t, d, "n1", NodeFailed).Error.Message, `agent profile "ghost" is not in the run snapshot`)
			}},
		{name: "an optional sandbox template the project lacks runs in the default sandbox",
			snap:  withNode("build", api.Node{Type: api.NodeScript, Run: "make", Sandbox: "ghost", SandboxOptional: true}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n5", NodeRunning)
				sbx := d.EnqueueTasks[0].JobSpec["sandbox"].(map[string]any)
				require.Equal(t, "", sbx["template"], "the runner's default")
				require.NotContains(t, sbx, "image")
				require.Equal(t, "process", sbx["minIsolation"])
			}},
		{name: "an optional sandbox template the project defines is used",
			snap:  withNode("build", api.Node{Type: api.NodeScript, Run: "make", Sandbox: "py", SandboxOptional: true}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n5", NodeRunning)
				sbx := d.EnqueueTasks[0].JobSpec["sandbox"].(map[string]any)
				require.Equal(t, "py", sbx["template"])
				require.Equal(t, "python:3.12", sbx["image"])
				require.Equal(t, "container", sbx["minIsolation"])
			}},
		{name: "unknown sandbox template fails the node",
			snap:  withNode("build", api.Node{Type: api.NodeScript, Run: "make", Sandbox: "ghost"}),
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Contains(t, onlyTransition(t, d, "n5", NodeFailed).Error.Message, `sandbox template "ghost"`)
			}},
		{name: "agent prompt includes feedback on a revisit",
			state: RunState{Run: run(RunRunning), Nodes: []Node{func() Node {
				n := nd("n9", "design", 2, api.NodeAgent, NodeReady)
				n.Feedback = "add tests"
				return n
			}()}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, "Build api. add tests", d.EnqueueTasks[0].JobSpec["agent"].(map[string]any)["prompt"])
			}},
		{name: "agent with queued task waits", state: RunState{Run: run(RunRunning), Nodes: []Node{agentRunning},
			Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskQueued, Attempt: 1}}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "agent task succeeded advances", state: RunState{Run: run(RunRunning), Nodes: []Node{agentRunning},
			Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskSucceeded, Attempt: 1, Outputs: map[string]any{"pr": "1"}}}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeSucceeded)
				require.Equal(t, "1", tr.Outputs["pr"])
				require.True(t, tr.Finish)
				spawned(t, d, "review", 1)
			}},
		{name: "latest attempt decides", state: RunState{Run: run(RunRunning), Nodes: []Node{agentRunning},
			Tasks: []Task{{ID: "t2", NodeID: "n1", Status: TaskSucceeded, Attempt: 2}, {ID: "t1", NodeID: "n1", Status: TaskFailed, Attempt: 1}}},
			check: func(t *testing.T, d Decision) { onlyTransition(t, d, "n1", NodeSucceeded) }},
		{name: "agent task failed fails the run", state: RunState{Run: run(RunRunning), Nodes: []Node{agentRunning},
			Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskFailed, Attempt: 1, Error: &Error{Message: "boom"}}}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeFailed)
				e := runTo(t, d, RunFailed)
				require.Equal(t, ErrCodeTaskFailed, e.Code)
				require.Equal(t, "boom", e.Message)
				require.Equal(t, "design", e.Node)
			}},
		{name: "agent task canceled fails the node", state: RunState{Run: run(RunRunning), Nodes: []Node{agentRunning},
			Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskCanceled, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeTaskCanceled, onlyTransition(t, d, "n1", NodeFailed).Error.Code)
			}},
		{name: "prompt evaluation error fails the node",
			snap: func(s *Snapshot) {
				n := s.Spec.Nodes["design"]
				n.Prompt = "${{ inputs.nope.deeper }}"
				s.Spec.Nodes["design"] = n
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Equal(t, ErrCodeExpression, tr.Error.Code)
				require.True(t, tr.Start)
				require.Empty(t, d.EnqueueTasks)
			}},
		{name: "node policy loosening mandatory fails the node",
			state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "loose", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n1", NodeFailed)
				require.Contains(t, tr.Error.Message, "agent.maxTurns")
			}},
		{name: "script ready renders run command", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n5", "build", 1, api.NodeScript, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, TaskKindScript, d.EnqueueTasks[0].Kind)
				require.Equal(t, "make api", d.EnqueueTasks[0].JobSpec["script"].(map[string]any)["run"])
			}},
		{name: "action ready renders arguments", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n6", "notify", 1, api.NodeAction, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				task := d.EnqueueTasks[0]
				require.Equal(t, TaskKindAction, task.Kind)
				action := task.JobSpec["action"].(map[string]any)
				require.Equal(t, "chat.post", action["name"])
				require.Equal(t, map[string]any{"text": "done r1", "n": float64(1)}, action["with"])
			}},
		{name: "human ready waits for approval", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n2", "review", 1, api.NodeHuman, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.True(t, onlyTransition(t, d, "n2", NodeWaitingApproval).Start)
				require.Len(t, d.Transitions, 1)
			}},
		{name: "human without decisions keeps waiting", state: RunState{Run: run(RunRunning), Nodes: []Node{review}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "approval advances", state: RunState{Run: run(RunRunning), Nodes: []Node{review},
			Approvals: []Approval{{NodeID: "n2", UserID: "bob", Decision: DecisionApprove}}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n2", NodeSucceeded)
				require.Equal(t, []any{"bob"}, tr.Outputs["approvedBy"])
				spawned(t, d, "deployed", 1)
			}},
		{name: "a submitted form becomes outputs.form", state: RunState{Run: run(RunRunning), Nodes: []Node{review},
			Approvals: []Approval{{NodeID: "n2", UserID: "bob", Decision: DecisionApprove, Form: map[string]any{"env": "prod"}}}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, map[string]any{"env": "prod"}, onlyTransition(t, d, "n2", NodeSucceeded).Outputs["form"])
			}},
		{name: "approvals for another node are ignored", state: RunState{Run: run(RunRunning), Nodes: []Node{review},
			Approvals: []Approval{{NodeID: "old", UserID: "bob", Decision: DecisionReject}}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "count 2 needs two people", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("p", "pair", 1, api.NodeHuman, NodeWaitingApproval)},
			Approvals: []Approval{{NodeID: "p", UserID: "bob", Decision: DecisionApprove}, {NodeID: "p", UserID: "bob", Decision: DecisionApprove}}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "count 2 with two people succeeds", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("p", "pair", 1, api.NodeHuman, NodeWaitingApproval)},
			Approvals: []Approval{{NodeID: "p", UserID: "carol", Decision: DecisionApprove}, {NodeID: "p", UserID: "bob", Decision: DecisionApprove}}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, []any{"bob", "carol"}, onlyTransition(t, d, "p", NodeSucceeded).Outputs["approvedBy"])
				require.Empty(t, d.CreateNodes) // pair has no next
			}},
		{name: "policy minApprovers raises the count",
			snap:  func(s *Snapshot) { s.Policy.Values["approval.minApprovers"] = float64(2) },
			state: RunState{Run: run(RunRunning), Nodes: []Node{review}, Approvals: []Approval{{NodeID: "n2", UserID: "bob", Decision: DecisionApprove}}},
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "reject goes back with feedback and a retro", state: RunState{Run: run(RunRunning),
			Nodes: []Node{doneDesign, review},
			Approvals: []Approval{
				{NodeID: "n2", UserID: "bob", Decision: DecisionReject, Comment: "add tests", CreatedAt: t0},
				{NodeID: "n2", UserID: "carol", Decision: DecisionApprove, CreatedAt: t0},
			}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n2", NodeRejected)
				require.Equal(t, "add tests", tr.Outputs["feedback"])
				s := spawned(t, d, "design", 2)
				require.Equal(t, "add tests", s.Feedback)
				require.Len(t, d.Artifacts, 1)
				require.Equal(t, "retro-review.md", d.Artifacts[0].Name)
				require.Contains(t, string(d.Artifacts[0].Content), "**bob**: add tests")
				require.Nil(t, d.RunTransition)
			}},
		{name: "rejections above maxRejects fail the run", state: RunState{Run: run(RunRunning),
			Nodes: []Node{
				nd("a", "review", 1, api.NodeHuman, NodeRejected), nd("b", "review", 2, api.NodeHuman, NodeRejected),
				nd("c", "review", 3, api.NodeHuman, NodeWaitingApproval),
			},
			Approvals: []Approval{{NodeID: "c", UserID: "bob", Decision: DecisionReject}}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "c", NodeRejected)
				require.Equal(t, ErrCodeMaxRejects, runTo(t, d, RunFailed).Code)
				require.Empty(t, d.CreateNodes)
				require.Len(t, d.Artifacts, 1, "the retro is written even when the run fails")
			}},
		{name: "reject without onReject fails the run", state: RunState{Run: run(RunRunning),
			Nodes:     []Node{nd("s", "strict", 1, api.NodeHuman, NodeWaitingApproval)},
			Approvals: []Approval{{NodeID: "s", UserID: "bob", Decision: DecisionReject}}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeRejected, runTo(t, d, RunFailed).Code)
				require.Contains(t, string(d.Artifacts[0].Content), "(no comment)")
			}},
		{name: "wait ready arms the timeout", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("n3", "deployed", 1, api.NodeWait, NodeReady)}}, now: t0,
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n3", NodeWaitingSignal)
				require.Equal(t, t0.Add(time.Hour), *d.WakeAt)
			}},
		{name: "matching signal is consumed", state: RunState{Run: run(RunRunning), Nodes: []Node{wait},
			Signals: []Signal{{ID: "s1", Name: "deployed", Payload: map[string]any{"env": "prod"}}}}, now: t0,
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "n3", NodeSucceeded)
				require.Equal(t, "prod", tr.Outputs["signal"].(map[string]any)["payload"].(map[string]any)["env"])
				require.Equal(t, []SignalConsumption{{SignalID: "s1", NodeID: "n3"}}, d.ConsumeSignals)
				spawned(t, d, "check", 1)
				require.Nil(t, d.WakeAt)
			}},
		{name: "non-matching signal re-arms the deadline", state: RunState{Run: run(RunRunning), Nodes: []Node{wait},
			Signals: []Signal{{ID: "s1", Name: "deployed", Payload: map[string]any{"env": "dev"}}, {ID: "s2", Name: "deployed"}}}, now: t0.Add(10 * time.Minute),
			check: func(t *testing.T, d Decision) {
				require.True(t, d.Empty())
				require.Equal(t, wait.StartedAt.Add(time.Hour), *d.WakeAt)
			}},
		{name: "consumed and other-name signals are ignored", state: RunState{Run: run(RunRunning), Nodes: []Node{wait},
			Signals: []Signal{{ID: "s1", Name: "deployed", Payload: map[string]any{"env": "prod"}, Consumed: true},
				{ID: "s2", Name: "other", Payload: map[string]any{"env": "prod"}}}}, now: t0,
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()) }},
		{name: "wait times out", state: RunState{Run: run(RunRunning), Nodes: []Node{wait}}, now: wait.StartedAt.Add(time.Hour),
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeTimeout, onlyTransition(t, d, "n3", NodeFailed).Error.Code)
				runTo(t, d, RunFailed)
				require.Nil(t, d.WakeAt)
			}},
		{name: "wait without timeout has no wakeup", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("o", "open", 1, api.NodeWait, NodeWaitingSignal)}}, now: t0.Add(100 * time.Hour),
			check: func(t *testing.T, d Decision) { require.True(t, d.Empty()); require.Nil(t, d.WakeAt) }},
		{name: "one signal satisfies only one wait", state: RunState{Run: run(RunRunning),
			Nodes:   []Node{nd("o1", "open", 1, api.NodeWait, NodeWaitingSignal), nd("o2", "open", 2, api.NodeWait, NodeWaitingSignal)},
			Signals: []Signal{{ID: "s1", Name: "go"}}},
			check: func(t *testing.T, d Decision) {
				require.Len(t, d.ConsumeSignals, 1)
				require.Equal(t, "o1", d.ConsumeSignals[0].NodeID)
				require.Len(t, d.Transitions, 1)
			}},
		{name: "gate true takes then", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("g", "check", 1, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				tr := onlyTransition(t, d, "g", NodeSucceeded)
				require.Equal(t, true, tr.Outputs["result"])
				spawned(t, d, "notify", 1)
			}},
		{name: "gate false takes else", state: RunState{Run: func() Run { r := run(RunRunning); r.Inputs["size"] = int64(1); return r }(),
			Nodes: []Node{nd("g", "check", 1, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) { spawned(t, d, "build", 1) }},
		{name: "loop revisit numbers visits", state: RunState{Run: func() Run { r := run(RunRunning); r.Inputs["size"] = int64(1); return r }(),
			Nodes: []Node{nd("g1", "check", 1, api.NodeGate, NodeSucceeded), nd("b1", "build", 1, api.NodeScript, NodeSucceeded),
				nd("g2", "check", 2, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) { spawned(t, d, "build", 2) }},
		{name: "gate beyond maxVisits fails", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("g", "check", 4, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeMaxVisits, onlyTransition(t, d, "g", NodeFailed).Error.Code)
				require.Equal(t, ErrCodeMaxVisits, runTo(t, d, RunFailed).Code)
			}},
		{name: "gate evaluation error fails", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("g", "bad-gate", 1, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeExpression, onlyTransition(t, d, "g", NodeFailed).Error.Code)
			}},
		{name: "gate sees previous node outputs",
			snap: func(s *Snapshot) {
				n := s.Spec.Nodes["check"]
				n.When = `nodes.design.outputs.pr == "7" && nodes.design.visit == 1`
				s.Spec.Nodes["check"] = n
			},
			state: RunState{Run: run(RunRunning), Nodes: []Node{
				func() Node { n := doneDesign; n.Outputs = map[string]any{"pr": "7"}; return n }(),
				nd("g", "check", 1, api.NodeGate, NodeReady)}},
			check: func(t *testing.T, d Decision) { spawned(t, d, "notify", 1) }},
		{name: "unsupported node type fails", state: RunState{Run: run(RunRunning), Nodes: []Node{nd("f", "later", 1, "teleport", NodeReady)}},
			check: func(t *testing.T, d Decision) {
				require.Equal(t, ErrCodeUnsupported, onlyTransition(t, d, "f", NodeFailed).Error.Code)
			}},
		{name: "a failure cancels sibling nodes and tasks", state: RunState{Run: run(RunRunning),
			Nodes: []Node{nd("g", "check", 9, api.NodeGate, NodeReady), agentRunning},
			Tasks: []Task{{ID: "t1", NodeID: "n1", Status: TaskRunning, Attempt: 1}}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "n1", NodeCanceled)
				require.Equal(t, []string{"t1"}, d.CancelTasks)
				runTo(t, d, RunFailed)
			}},
		{name: "failure stops processing later nodes", state: RunState{Run: run(RunRunning),
			Nodes: []Node{nd("g", "check", 9, api.NodeGate, NodeReady), nd("x", "design", 1, api.NodeAgent, NodeReady)}},
			check: func(t *testing.T, d Decision) {
				onlyTransition(t, d, "x", NodeCanceled)
				require.Empty(t, d.EnqueueTasks)
				require.Len(t, d.Transitions, 2)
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
				now = t0
			}
			tc.check(t, reconcile(t, snap, tc.state, now))
		})
	}
	require.GreaterOrEqual(t, len(cases), 30)
}

func TestReconcileErrors(t *testing.T) {
	r, err := NewReconciler()
	require.NoError(t, err)
	_, err = r.Reconcile(testSnapshot(), RunState{Run: run(RunRunning), Nodes: []Node{nd("x", "ghost", 1, api.NodeGate, NodeReady)}}, t0)
	require.ErrorContains(t, err, `"ghost" is not in the workflow snapshot`)
	_, err = r.Reconcile(testSnapshot(), RunState{Run: run(RunRunning), Nodes: []Node{nd("n1", "design", 1, api.NodeAgent, NodeRunning)}}, t0)
	require.ErrorContains(t, err, "has no task")
	snap := testSnapshot()
	snap.Spec.Start = "ghost"
	_, err = r.Reconcile(snap, RunState{Run: run(RunPending)}, t0)
	require.Error(t, err)
}

func TestRetroMarkdownIndentsMultilineComments(t *testing.T) {
	md := retroMarkdown(Node{Key: "review", Visit: 2}, []Approval{{UserID: "bob", Comment: "one\ntwo"}})
	require.True(t, strings.HasPrefix(md, "# Retro: review (visit 2)"))
	require.Contains(t, md, "- **bob**: one\n  two\n")
}
