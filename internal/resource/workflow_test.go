package resource

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

var testRoles = []string{"BA", "SA", "Dev", "QA"}

// designExample loads the DESIGN §8.1 workflow, the reference valid workflow.
func designExample(t *testing.T) api.WorkflowSpec {
	t.Helper()
	raw, err := os.ReadFile("testdata/feature-delivery.yaml")
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	obj, err := api.Parse(doc)
	require.NoError(t, err)
	spec, err := api.DecodeSpec[api.WorkflowSpec](obj)
	require.NoError(t, err)
	return spec
}

func validate(spec api.WorkflowSpec) error {
	return ValidateWorkflow(spec, WorkflowContext{Roles: testRoles, Policy: policy.DefaultRegistry()})
}

func TestValidateWorkflowDesignExample(t *testing.T) {
	require.NoError(t, validate(designExample(t)))
}

// ADR 0047: agentFix passes the schema and validation on an agent template.
func TestValidateWorkflowAgentFix(t *testing.T) {
	raw, err := os.ReadFile("testdata/feature-delivery.yaml")
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(strings.Replace(string(raw), "onConflict: fail", "onConflict: agentFix", 1)), &doc))
	obj, err := api.Parse(doc)
	require.NoError(t, err)
	spec, err := api.DecodeSpec[api.WorkflowSpec](obj)
	require.NoError(t, err)
	require.Equal(t, api.OnConflictAgentFix, spec.Nodes["build"].Integrate.OnConflict)
	require.NoError(t, validate(spec))

	require.NoError(t, yaml.Unmarshal([]byte(strings.Replace(string(raw), "onConflict: fail", "onConflict: magic", 1)), &doc))
	_, err = api.Parse(doc)
	require.Error(t, err, "the schema knows the values")
}

func TestValidateWorkflowRejects(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(s *api.WorkflowSpec)
		want   string
	}{
		{
			name:   "start missing",
			mutate: func(s *api.WorkflowSpec) { s.Start = "nope" },
			want:   `spec.start: node "nope" does not exist`,
		},
		{
			name: "outputsSchema does not compile",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) { n.OutputsSchema = map[string]any{"type": "strin"} })
			},
			want: "spec.nodes.design.outputsSchema: ",
		},
		{
			name: "form refers outside itself",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "review-design", func(n *api.Node) { n.Form = map[string]any{"$ref": "file:///etc/passwd"} })
			},
			want: "spec.nodes.review-design.form: ",
		},
		{
			name: "input items do not compile",
			mutate: func(s *api.WorkflowSpec) {
				s.Inputs["list"] = api.InputSpec{Type: "array", Items: map[string]any{"type": 7}}
			},
			want: "spec.inputs.list.items: ",
		},
		{
			name:   "dangling next",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.Next = "review" }) },
			want:   `spec.nodes.design.next: node "review" does not exist`,
		},
		{
			name:   "dangling onReject.goto",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "review-design", func(n *api.Node) { n.OnReject.Goto = "x" }) },
			want:   `spec.nodes.review-design.onReject.goto: node "x" does not exist`,
		},
		{
			name:   "gate cycle without maxVisits",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "check-spec", func(n *api.Node) { n.MaxVisits = 0 }) },
			want:   "unbounded cycle check-spec → spec → check-spec",
		},
		{
			name: "cycle through plain next edges",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "open-mr", func(n *api.Node) { n.Next = "integration-test" })
			},
			want: "unbounded cycle integration-test → wait-ci → open-mr → integration-test",
		},
		{
			name:   "self loop",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "open-mr", func(n *api.Node) { n.Next = "open-mr" }) },
			want:   "unbounded cycle open-mr → open-mr",
		},
		{
			name: "no reachable terminal",
			mutate: func(s *api.WorkflowSpec) {
				// spec → check-spec ⇄ spec only (bounded, so no cycle error), never terminates.
				setNode(s, "check-spec", func(n *api.Node) { n.Then = "spec" })
			},
			want: `no terminal node (a non-gate node without next) is reachable from start "spec"`,
		},
		{
			name:   "unknown runBy role",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "spec", func(n *api.Node) { n.RunBy = "PM" }) },
			want:   `spec.nodes.spec.runBy: role "PM" is not defined (known roles: BA, Dev, QA, SA)`,
		},
		{
			name:   "unknown approver role",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "review-design", func(n *api.Node) { n.Approvers.Role = "CTO" }) },
			want:   `spec.nodes.review-design.approvers.role: role "CTO" is not defined`,
		},
		{
			name: "unknown role inside foreach template",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "build", func(n *api.Node) { n.Template.RunBy = "Ops" })
			},
			want: `spec.nodes.build.template.runBy: role "Ops" is not defined`,
		},
		{
			name:   "gate condition does not compile",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "check-spec", func(n *api.Node) { n.When = "has(feedback)" }) },
			want:   "spec.nodes.check-spec.when:",
		},
		{
			name:   "gate condition is not bool",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "check-spec", func(n *api.Node) { n.When = "'yes'" }) },
			want:   "must evaluate to bool",
		},
		{
			name:   "gate with next",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "check-spec", func(n *api.Node) { n.Next = "design" }) },
			want:   "spec.nodes.check-spec.next: a gate node uses then/else, not next",
		},
		{
			name:   "prompt uses item outside foreach",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.Prompt = "${{ item.id }}" }) },
			want:   "spec.nodes.design.prompt:",
		},
		{
			name: "foreach template of the wrong type",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "build", func(n *api.Node) { n.Template = &api.Node{Type: api.NodeGate, When: "true", Then: "a", Else: "b"} })
			},
			want: "a foreach template must be an agent or script node",
		},
		{
			name: "agentFix on a script template",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "build", func(n *api.Node) {
					n.Template = &api.Node{Type: api.NodeScript, Run: "make"}
					n.Integrate = &api.Integrate{OnConflict: api.OnConflictAgentFix}
				})
			},
			want: "spec.nodes.build.integrate.onConflict: agentFix needs an agent template",
		},
		{
			name:   "foreach template with next",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "build", func(n *api.Node) { n.Template.Next = "open-mr" }) },
			want:   "spec.nodes.build.template.next: not allowed in a foreach template",
		},
		{
			name:   "sandboxOptional without a template name",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.SandboxOptional = true }) },
			want:   "spec.nodes.design.sandboxOptional: needs a sandbox template name in sandbox",
		},
		{
			name: "sandboxOptional on a gate node",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "check-spec", func(n *api.Node) { n.SandboxOptional = true })
			},
			want: "spec.nodes.check-spec.sandboxOptional: not allowed on a gate node",
		},
		{
			name: "knowledge context on a script node",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "integration-test", func(n *api.Node) {
					n.Context = &api.NodeContext{Knowledge: []api.KnowledgeQuery{{Query: "x"}}}
				})
			},
			want: "spec.nodes.integration-test.context: not allowed on a script node",
		},
		{
			name: "knowledge query problems",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Context = &api.NodeContext{Knowledge: []api.KnowledgeQuery{
						{Query: " "}, {Query: "${{ nope( }}"}, {Query: "x", K: 21}, {Query: "x", Sources: []string{"adrs", "Bad Name", "adrs"}},
					}}
				})
			},
			want: "spec.nodes.design.context.knowledge[0].query: is required",
		},
		{
			name: "all knowledge queries",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Context = &api.NodeContext{Knowledge: []api.KnowledgeQuery{
						{All: true, Sources: []string{"lessons"}}, {All: true, Query: "x", Sources: []string{"a"}},
						{All: true, K: 3, Sources: []string{"a"}}, {All: true}, {All: true, Sources: []string{"a", "a"}},
					}}
				})
			},
			want: "spec.nodes.design.context.knowledge[1].query: not with all: an all query reads every document of its sources; " +
				"spec.nodes.design.context.knowledge[2].k: not with all: an all query is bounded by 32768 bytes; " +
				"spec.nodes.design.context.knowledge[3].sources: required with all; " +
				`spec.nodes.design.context.knowledge[4].sources[1]: "a" is listed twice`,
		},
		{
			name: "lesson bounds",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Lessons = &api.NodeLessons{Max: 11, AppliesTo: []string{"org", "team", "org"}}
				})
			},
			want: "spec.nodes.design.lessons.appliesTo[1]: must be one of [project unit org]; spec.nodes.design.lessons.appliesTo[2]: \"org\" is listed twice; spec.nodes.design.lessons.max: between 1 and 10",
		},
		{
			name: "lessons on a script node",
			mutate: func(s *api.WorkflowSpec) {
				for k, n := range s.Nodes {
					if n.Type == api.NodeScript {
						n.Lessons = &api.NodeLessons{}
						s.Nodes[k] = n
						return
					}
				}
				panic("no script node")
			},
			want: "lessons: not allowed on a script node",
		},
		{
			name: "knowledge search call cap",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Context = &api.NodeContext{KnowledgeSearch: &api.KnowledgeSearch{MaxCalls: 101}}
				})
			},
			want: "spec.nodes.design.context.knowledgeSearch.maxCalls: between 1 and 100",
		},
		{
			name: "knowledge search source names",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Context = &api.NodeContext{KnowledgeSearch: &api.KnowledgeSearch{Sources: []string{"a", "a"}}}
				})
			},
			want: `spec.nodes.design.context.knowledgeSearch.sources[1]: "a" is listed twice`,
		},
		{
			name:   "field of another node type",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.When = "true" }) },
			want:   "spec.nodes.design.when: not allowed on a agent node",
		},
		{
			name:   "agent without profile",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.Agent = "" }) },
			want:   "spec.nodes.design.agent: is required",
		},
		{
			name:   "wait match must be bool",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "wait-ci", func(n *api.Node) { n.Match = "size(signal)" }) },
			want:   "spec.nodes.wait-ci.match:",
		},
		{
			name:   "bad wait timeout",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "wait-ci", func(n *api.Node) { n.Timeout = "2 hours" }) },
			want:   `spec.nodes.wait-ci.timeout: must be a positive duration such as 2h, got "2 hours"`,
		},
		{
			name: "failOn repeats the awaited signal",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "wait-ci", func(n *api.Node) { n.FailOn = []string{"ci.pipeline.failed", n.Signal} })
			},
			want: `spec.nodes.wait-ci.failOn[1]: "ci.pipeline.succeeded" is the signal the node waits for`,
		},
		{
			name:   "failOn lists a signal twice",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "wait-ci", func(n *api.Node) { n.FailOn = []string{"x", "x"} }) },
			want:   `spec.nodes.wait-ci.failOn[1]: "x" is listed twice`,
		},
		{
			name:   "failOn only on a wait",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "design", func(n *api.Node) { n.FailOn = []string{"x"} }) },
			want:   "spec.nodes.design.failOn:",
		},
		{
			name: "action argument template",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "open-mr", func(n *api.Node) { n.With = map[string]any{"title": "${{ nope }}"} })
			},
			want: "spec.nodes.open-mr.with.title:",
		},
		{
			name:   "human without approvers or form",
			mutate: func(s *api.WorkflowSpec) { setNode(s, "review-design", func(n *api.Node) { n.Approvers = nil }) },
			want:   "spec.nodes.review-design: a human node needs approvers or a form",
		},
		{
			name: "unknown policy field on a node",
			mutate: func(s *api.WorkflowSpec) {
				setNode(s, "design", func(n *api.Node) {
					n.Policy = &api.PolicyBody{Defaults: map[string]any{"agent": map[string]any{"maxTokens": 5}}}
				})
			},
			want: "spec.nodes.design.policy.defaults.agent.maxTokens: unknown policy field",
		},
		{
			name: "bad node key",
			mutate: func(s *api.WorkflowSpec) {
				s.Nodes["Open_MR"] = api.Node{Type: api.NodeAction, Action: "notify.slack"}
			},
			want: "spec.nodes.Open_MR: node key must be lowercase",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := designExample(t)
			tt.mutate(&spec)

			err := validate(spec)

			require.ErrorContains(t, err, tt.want)
		})
	}
}

func issueTrigger(inputs map[string]string) func(s *api.WorkflowSpec) {
	return func(s *api.WorkflowSpec) {
		s.Triggers = &api.Triggers{Issue: &api.IssueTrigger{Label: "bloomery", Inputs: inputs}}
	}
}

func TestValidateIssueTrigger(t *testing.T) {
	ok := designExample(t)
	issueTrigger(map[string]string{"requirement": "${{ issue.title }}\n\n${{ issue.body }}"})(&ok)
	require.NoError(t, validate(ok))

	for name, tt := range map[string]struct {
		inputs map[string]string
		want   string
	}{
		"required input left out": {map[string]string{},
			`spec.triggers.issue.inputs: required input "requirement" must be filled from the issue`},
		"undeclared input": {map[string]string{"requirement": "x", "extra": "y"},
			`spec.triggers.issue.inputs.extra: the workflow declares no input "extra"`},
		"not a string input": {map[string]string{"requirement": "x", "stories": "${{ issue.body }}"},
			`spec.triggers.issue.inputs.stories: input "stories" is a array; triggers fill only string inputs`},
		"run variables do not exist yet": {map[string]string{"requirement": "${{ run.id }}"},
			`spec.triggers.issue.inputs.requirement:`},
		"broken template": {map[string]string{"requirement": "${{ issue.title "}, `spec.triggers.issue.inputs.requirement:`},
	} {
		t.Run(name, func(t *testing.T) {
			spec := designExample(t)
			issueTrigger(tt.inputs)(&spec)
			require.ErrorContains(t, validate(spec), tt.want)
		})
	}
}

func TestValidateWorkflowBoundedHumanLoop(t *testing.T) {
	spec := api.WorkflowSpec{
		Start: "draft",
		Nodes: map[string]api.Node{
			"draft":  {Type: api.NodeAgent, Agent: "w", Prompt: "write", Next: "review"},
			"review": {Type: api.NodeHuman, Approvers: &api.Approvers{Role: "QA"}, OnReject: &api.OnReject{Goto: "draft", MaxRejects: 3}, Next: "done"},
			"done":   {Type: api.NodeAction, Action: "notify.slack"},
		},
	}
	require.NoError(t, validate(spec))

	spec.Nodes["review"] = api.Node{Type: api.NodeHuman, Approvers: &api.Approvers{Role: "QA"}, OnReject: &api.OnReject{Goto: "draft"}, Next: "done"}
	require.ErrorContains(t, validate(spec), "unbounded cycle draft → review → draft")
}

func TestValidateWorkflowReportsAllProblems(t *testing.T) {
	spec := designExample(t)
	setNode(&spec, "spec", func(n *api.Node) { n.RunBy = "PM" })
	setNode(&spec, "design", func(n *api.Node) { n.Agent = "" })
	var pe *ProblemsError
	require.ErrorAs(t, validate(spec), &pe)
	require.Len(t, pe.Problems, 2)
}

func setNode(s *api.WorkflowSpec, key string, f func(*api.Node)) {
	n := s.Nodes[key]
	if n.Template != nil {
		tmpl := *n.Template
		n.Template = &tmpl
	}
	if n.Approvers != nil {
		a := *n.Approvers
		n.Approvers = &a
	}
	if n.OnReject != nil {
		o := *n.OnReject
		n.OnReject = &o
	}
	f(&n)
	s.Nodes[key] = n
}

func TestValidateSubflow(t *testing.T) {
	withSubflow := func(n api.Node, outputs map[string]string) api.WorkflowSpec {
		spec := designExample(t)
		setNode(&spec, "open-mr", func(m *api.Node) { m.Next = "review-flow" })
		n.Type = api.NodeSubflow
		spec.Nodes["review-flow"] = n
		spec.Outputs = outputs
		return spec
	}
	require.NoError(t, validate(withSubflow(api.Node{Workflow: "security-review",
		With: map[string]any{"target": "${{ run.branch }}"}}, map[string]string{"mr": "${{ nodes['open-mr'].outputs.url }}"})))

	for name, tt := range map[string]struct {
		node    api.Node
		outputs map[string]string
		want    string
	}{
		"workflow is required":       {api.Node{}, nil, "spec.nodes.review-flow.workflow: is required"},
		"workflow must be a name":    {api.Node{Workflow: "Bad Name"}, nil, `"Bad Name" is not a workflow name`},
		"with is checked":            {api.Node{Workflow: "x", With: map[string]any{"a": "${{ nope("}}, nil, "spec.nodes.review-flow.with.a:"},
		"agent fields are not taken": {api.Node{Workflow: "x", Prompt: "hi"}, nil, "spec.nodes.review-flow.prompt: not allowed on a subflow node"},
		"output templates compile":   {api.Node{Workflow: "x"}, map[string]string{"mr": "${{ nodes["}, "spec.outputs.mr:"},
		"output names are checked":   {api.Node{Workflow: "x"}, map[string]string{"bad-name": "x"}, "spec.outputs.bad-name: output names"},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, validate(withSubflow(tt.node, tt.outputs)), tt.want)
		})
	}
}
