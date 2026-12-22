package resource

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/expr"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/schema"
)

// Problem is one semantic error at a path inside a resource spec.
type Problem struct {
	Path    string
	Message string
}

func (p Problem) String() string { return p.Path + ": " + p.Message }

// ProblemsError lists every semantic problem found in a resource.
type ProblemsError struct {
	Problems []Problem
}

func (e *ProblemsError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.String()
	}
	return strings.Join(parts, "; ")
}

// WorkflowContext is what a workflow is checked against.
type WorkflowContext struct {
	// Roles are the job roles runBy/approvers may use: the project's jobRoles,
	// or the pack's roles for a workflow shipped in a pack.
	Roles []string
	// Policy validates the workflow and node policy layers.
	Policy *policy.Registry
}

var nodeKeyPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// ValidateWorkflow checks the graph and node rules of DESIGN §8.4 and compiles
// every expression. It returns a *ProblemsError listing all problems.
func ValidateWorkflow(spec api.WorkflowSpec, wctx WorkflowContext) error {
	envs, err := newEnvs()
	if err != nil {
		return err
	}
	v := &wfValidator{spec: spec, ctx: wctx, envs: envs}
	v.run()
	if len(v.problems) == 0 {
		return nil
	}
	sort.SliceStable(v.problems, func(i, j int) bool { return v.problems[i].Path < v.problems[j].Path })
	return &ProblemsError{Problems: v.problems}
}

type envs struct{ node, foreach, wait, trigger *expr.Env }

func newEnvs() (envs, error) {
	var e envs
	var err error
	if e.node, err = expr.NewEnv(expr.ContextNode); err != nil {
		return e, err
	}
	if e.foreach, err = expr.NewEnv(expr.ContextForeach); err != nil {
		return e, err
	}
	if e.wait, err = expr.NewEnv(expr.ContextWait); err != nil {
		return e, err
	}
	if e.trigger, err = expr.NewEnv(expr.ContextTrigger); err != nil {
		return e, err
	}
	return e, nil
}

type wfValidator struct {
	spec     api.WorkflowSpec
	ctx      WorkflowContext
	envs     envs
	problems []Problem
}

func (v *wfValidator) addf(path, format string, args ...any) {
	v.problems = append(v.problems, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
}

func (v *wfValidator) run() {
	v.checkPolicy("spec.policy", v.spec.Policy)
	for _, name := range sortedMapKeys(v.spec.Inputs) {
		v.checkSchema("spec.inputs."+name+".items", v.spec.Inputs[name].Items)
	}
	v.checkTriggers()
	v.checkOutputs()
	if _, ok := v.spec.Nodes[v.spec.Start]; !ok {
		v.addf("spec.start", "node %q does not exist", v.spec.Start)
	}
	for _, key := range v.keys() {
		path := "spec.nodes." + key
		if !nodeKeyPattern.MatchString(key) || len(key) > 63 {
			v.addf(path, "node key must be lowercase letters, digits and '-'")
		}
		n := v.spec.Nodes[key]
		v.checkNode(path, n, v.envs.node)
		for _, e := range edges(n) {
			if _, ok := v.spec.Nodes[e.to]; !ok {
				v.addf(path+"."+e.field, "node %q does not exist", e.to)
			}
		}
	}
	if len(v.problems) > 0 {
		return // graph checks need valid edges
	}
	v.checkCycles()
	v.checkTerminalReachable()
}

// checkTriggers checks an issue trigger fills only string inputs the
// workflow declares, with templates over issue, and covers every required
// input: nobody can type the rest in when a label starts the run.
func (v *wfValidator) checkTriggers() {
	if v.spec.Triggers == nil || v.spec.Triggers.Issue == nil {
		return
	}
	const path = "spec.triggers.issue.inputs"
	tr := v.spec.Triggers.Issue
	for _, name := range slices.Sorted(maps.Keys(tr.Inputs)) {
		in, ok := v.spec.Inputs[name]
		switch {
		case !ok:
			v.addf(path+"."+name, "the workflow declares no input %q", name)
		case in.Type != "string":
			v.addf(path+"."+name, "input %q is a %s; triggers fill only string inputs", name, in.Type)
		default:
			v.template(path+"."+name, tr.Inputs[name], v.envs.trigger)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(v.spec.Inputs)) {
		if _, ok := tr.Inputs[name]; v.spec.Inputs[name].Required && !ok {
			v.addf(path, "required input %q must be filled from the issue", name)
		}
	}
}

func (v *wfValidator) keys() []string {
	keys := make([]string, 0, len(v.spec.Nodes))
	for k := range v.spec.Nodes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// edge is a transition between nodes. Bounded edges are the ones counted by a
// gate's maxVisits or a human's maxRejects.
type edge struct {
	field   string
	to      string
	bounded bool
}

func edges(n api.Node) []edge {
	var out []edge
	switch n.Type {
	case api.NodeGate:
		bounded := n.MaxVisits > 0
		if n.Then != "" {
			out = append(out, edge{"then", n.Then, bounded})
		}
		if n.Else != "" {
			out = append(out, edge{"else", n.Else, bounded})
		}
		return out
	case api.NodeHuman:
		if n.OnReject != nil && n.OnReject.Goto != "" {
			out = append(out, edge{"onReject.goto", n.OnReject.Goto, n.OnReject.MaxRejects > 0})
		}
	}
	if n.Next != "" {
		out = append(out, edge{"next", n.Next, false})
	}
	return out
}

// checkCycles rejects any cycle that has no bounded edge (DESIGN §8.4).
func (v *wfValidator) checkCycles() {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack []string
	var visit func(k string) []string
	visit = func(k string) []string {
		color[k] = grey
		stack = append(stack, k)
		for _, e := range edges(v.spec.Nodes[k]) {
			if e.bounded {
				continue
			}
			switch color[e.to] {
			case grey:
				i := slices.Index(stack, e.to)
				return append(slices.Clone(stack[i:]), e.to)
			case white:
				if c := visit(e.to); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[k] = black
		return nil
	}
	for _, k := range v.keys() {
		if color[k] != white {
			continue
		}
		if cycle := visit(k); cycle != nil {
			v.addf("spec.nodes", "unbounded cycle %s: add maxVisits to a gate or onReject.maxRejects to a human node in the cycle",
				strings.Join(cycle, " → "))
			return
		}
	}
}

func (v *wfValidator) checkTerminalReachable() {
	seen := map[string]bool{v.spec.Start: true}
	queue := []string{v.spec.Start}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		n := v.spec.Nodes[k]
		if n.Type != api.NodeGate && n.Next == "" {
			return
		}
		for _, e := range edges(n) {
			if !seen[e.to] {
				seen[e.to] = true
				queue = append(queue, e.to)
			}
		}
	}
	v.addf("spec.nodes", "no terminal node (a non-gate node without next) is reachable from start %q", v.spec.Start)
}

// nodeFields lists which type-specific fields each node type accepts.
var nodeFields = map[string][]string{
	api.NodeAgent:   {"agent", "prompt", "produces", "verify", "outputsSchema", "sandbox", "sandboxOptional", "dataPlan", "context", "lessons", "runsOn"},
	api.NodeScript:  {"run", "sandbox", "sandboxOptional", "dataPlan", "produces", "outputsSchema", "runsOn"},
	api.NodeGate:    {"when", "then", "else", "maxVisits"},
	api.NodeHuman:   {"approvers", "separationOfDuties", "onReject", "form"},
	api.NodeWait:    {"signal", "match", "timeout", "failOn"},
	api.NodeForeach: {"items", "maxParallel", "integrate", "template", "runsOn"},
	api.NodeAction:  {"action", "with"},
	api.NodeSubflow: {"workflow", "with"},
}

func setFields(n api.Node) []string {
	all := []struct {
		name string
		set  bool
	}{
		{"agent", n.Agent != ""}, {"prompt", n.Prompt != ""}, {"produces", len(n.Produces) > 0},
		{"verify", n.Verify}, {"outputsSchema", n.OutputsSchema != nil}, {"context", n.Context != nil},
		{"lessons", n.Lessons != nil}, {"runsOn", n.RunsOn != nil},
		{"run", n.Run != ""}, {"sandbox", n.Sandbox != ""}, {"sandboxOptional", n.SandboxOptional}, {"dataPlan", n.DataPlan != ""},
		{"when", n.When != ""}, {"then", n.Then != ""}, {"else", n.Else != ""}, {"maxVisits", n.MaxVisits != 0},
		{"approvers", n.Approvers != nil}, {"separationOfDuties", n.SeparationOfDuties},
		{"onReject", n.OnReject != nil}, {"form", n.Form != nil},
		{"signal", n.Signal != ""}, {"match", n.Match != ""}, {"timeout", n.Timeout != ""}, {"failOn", len(n.FailOn) > 0},
		{"items", n.Items != ""}, {"maxParallel", n.MaxParallel != 0}, {"integrate", n.Integrate != nil},
		{"template", n.Template != nil}, {"action", n.Action != ""}, {"with", n.With != nil},
		{"workflow", n.Workflow != ""},
	}
	var out []string
	for _, f := range all {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

func (v *wfValidator) checkNode(path string, n api.Node, env *expr.Env) {
	allowed, ok := nodeFields[n.Type]
	if !ok {
		v.addf(path+".type", "unknown node type %q", n.Type)
		return
	}
	for _, f := range setFields(n) {
		if !slices.Contains(allowed, f) {
			v.addf(path+"."+f, "not allowed on a %s node", n.Type)
		}
	}
	v.checkRole(path+".runBy", n.RunBy)
	v.checkPolicy(path+".policy", n.Policy)
	v.checkSchema(path+".outputsSchema", n.OutputsSchema)
	v.checkSchema(path+".form", n.Form)
	if n.SandboxOptional && n.Sandbox == "" {
		v.addf(path+".sandboxOptional", "needs a sandbox template name in sandbox")
	}

	switch n.Type {
	case api.NodeAgent:
		v.require(path+".agent", n.Agent)
		v.require(path+".prompt", n.Prompt)
		v.template(path+".prompt", n.Prompt, env)
		v.checkContext(path+".context", n.Context, env)
		v.checkLessons(path+".lessons", n.Lessons)
	case api.NodeScript:
		v.require(path+".run", n.Run)
		v.template(path+".run", n.Run, env)
	case api.NodeGate:
		v.require(path+".then", n.Then)
		v.require(path+".else", n.Else)
		if n.Next != "" {
			v.addf(path+".next", "a gate node uses then/else, not next")
		}
		if v.require(path+".when", n.When) {
			if _, err := env.CompileBool(n.When); err != nil {
				v.addf(path+".when", "%v", err)
			}
		}
	case api.NodeHuman:
		v.checkHuman(path, n)
	case api.NodeWait:
		v.require(path+".signal", n.Signal)
		if n.Match != "" {
			if _, err := v.envs.wait.CompileBool(n.Match); err != nil {
				v.addf(path+".match", "%v", err)
			}
		}
		if n.Timeout != "" {
			if d, err := time.ParseDuration(n.Timeout); err != nil || d <= 0 {
				v.addf(path+".timeout", "must be a positive duration such as 2h, got %q", n.Timeout)
			}
		}
		for i, name := range n.FailOn {
			switch {
			case name == "":
				v.addf(fmt.Sprintf("%s.failOn[%d]", path, i), "must name a signal")
			case name == n.Signal:
				v.addf(fmt.Sprintf("%s.failOn[%d]", path, i), "%q is the signal the node waits for", name)
			case slices.Contains(n.FailOn[:i], name):
				v.addf(fmt.Sprintf("%s.failOn[%d]", path, i), "%q is listed twice", name)
			}
		}
	case api.NodeForeach:
		v.checkForeach(path, n)
	case api.NodeAction:
		v.require(path+".action", n.Action)
		v.templatesIn(path+".with", n.With, env)
	case api.NodeSubflow:
		if v.require(path+".workflow", n.Workflow) && !api.ValidName(n.Workflow) {
			v.addf(path+".workflow", "%q is not a workflow name", n.Workflow)
		}
		v.templatesIn(path+".with", n.With, env)
	}
}

// checkOutputs compiles the templates a run renders when it succeeds.
func (v *wfValidator) checkOutputs() {
	for _, name := range slices.Sorted(maps.Keys(v.spec.Outputs)) {
		path := "spec.outputs." + name
		if !outputNamePattern.MatchString(name) {
			v.addf(path, "output names are letters, digits and '_', starting with a letter")
		}
		v.template(path, v.spec.Outputs[name], v.envs.node)
	}
}

var outputNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,62}$`)

// checkLessons bounds what an agent node may propose (ADR 0026).
func (v *wfValidator) checkLessons(path string, l *api.NodeLessons) {
	if l == nil {
		return
	}
	if l.Max < 0 || l.Max > api.MaxNodeLessons {
		v.addf(path+".max", "between 1 and %d", api.MaxNodeLessons)
	}
	for i, t := range l.AppliesTo {
		p := fmt.Sprintf("%s.appliesTo[%d]", path, i)
		switch {
		case !slices.Contains(api.LessonTargets, t):
			v.addf(p, "must be one of %v", api.LessonTargets)
		case slices.Contains(l.AppliesTo[:i], t):
			v.addf(p, "%q is listed twice", t)
		}
	}
}

func (v *wfValidator) checkHuman(path string, n api.Node) {
	if n.Approvers == nil && n.Form == nil {
		v.addf(path, "a human node needs approvers or a form")
	}
	if n.Approvers != nil {
		v.checkRole(path+".approvers.role", n.Approvers.Role)
	}
	if n.OnReject != nil && n.Approvers == nil {
		v.addf(path+".onReject", "requires approvers")
	}
	if n.SeparationOfDuties && n.Approvers == nil {
		v.addf(path+".separationOfDuties", "requires approvers")
	}
}

func (v *wfValidator) checkForeach(path string, n api.Node) {
	if v.require(path+".items", n.Items) {
		if _, err := v.envs.node.Compile(n.Items); err != nil {
			v.addf(path+".items", "%v", err)
		}
	}
	if n.Template == nil {
		v.addf(path+".template", "is required")
		return
	}
	t := *n.Template
	tpath := path + ".template"
	if t.Type != api.NodeAgent && t.Type != api.NodeScript {
		v.addf(tpath+".type", "a foreach template must be an agent or script node, got %q", t.Type)
		return
	}
	if t.Next != "" {
		v.addf(tpath+".next", "not allowed in a foreach template")
	}
	v.checkNode(tpath, t, v.envs.foreach)
	if n.Integrate != nil && n.Integrate.OnConflict == api.OnConflictAgentFix && t.Type != api.NodeAgent {
		v.addf(path+".integrate.onConflict", "agentFix needs an agent template: its agent resolves the conflicts (ADR 0047)")
	}
}

// checkContext checks an agent node's knowledge queries (ADR 0026). The
// sources are checked against policy when the task is created: what a
// project may read can change after the workflow is applied.
func (v *wfValidator) checkContext(path string, c *api.NodeContext, env *expr.Env) {
	if c == nil {
		return
	}
	if len(c.Knowledge) > api.MaxNodeKnowledgeQueries {
		v.addf(path+".knowledge", "at most %d queries", api.MaxNodeKnowledgeQueries)
	}
	if s := c.KnowledgeSearch; s != nil {
		if s.MaxCalls < 0 || s.MaxCalls > api.MaxKnowledgeCalls {
			v.addf(path+".knowledgeSearch.maxCalls", "between 1 and %d", api.MaxKnowledgeCalls)
		}
		v.checkSourceNames(path+".knowledgeSearch.sources", s.Sources)
	}
	for i, q := range c.Knowledge {
		p := fmt.Sprintf("%s.knowledge[%d]", path, i)
		if q.All {
			switch {
			case q.Query != "":
				v.addf(p+".query", "not with all: an all query reads every document of its sources")
			case q.K != 0:
				v.addf(p+".k", "not with all: an all query is bounded by %d bytes", api.MaxKnowledgeAllBytes)
			case len(q.Sources) == 0:
				v.addf(p+".sources", "required with all")
			}
			v.checkSourceNames(p+".sources", q.Sources)
			continue
		}
		if v.require(p+".query", strings.TrimSpace(q.Query)) {
			v.template(p+".query", q.Query, env)
		}
		if q.K < 0 || q.K > api.MaxNodeKnowledgePassages {
			v.addf(p+".k", "between 1 and %d", api.MaxNodeKnowledgePassages)
		}
		v.checkSourceNames(p+".sources", q.Sources)
	}
}

func (v *wfValidator) checkSourceNames(path string, sources []string) {
	for j, s := range sources {
		if !api.ValidName(s) {
			v.addf(fmt.Sprintf("%s[%d]", path, j), "%q is not a resource name", s)
		}
		if slices.Index(sources, s) != j {
			v.addf(fmt.Sprintf("%s[%d]", path, j), "%q is listed twice", s)
		}
	}
}

func (v *wfValidator) require(path, value string) bool {
	if value == "" {
		v.addf(path, "is required")
		return false
	}
	return true
}

func (v *wfValidator) checkRole(path, role string) {
	if role != "" && !slices.Contains(v.ctx.Roles, role) {
		known := slices.Clone(v.ctx.Roles)
		sort.Strings(known)
		v.addf(path, "role %q is not defined (known roles: %s)", role, strings.Join(known, ", "))
	}
}

func (v *wfValidator) checkSchema(path string, s map[string]any) {
	v.problems = append(v.problems, schemaProblems(path, s)...)
}

// schemaProblems refuses a JSON Schema that does not compile, which would
// otherwise fail the run that first uses it.
func schemaProblems(path string, s map[string]any) []Problem {
	if s == nil {
		return nil
	}
	if _, err := schema.CompileMap("spec", s); err != nil {
		return []Problem{{Path: path, Message: err.Error()}}
	}
	return nil
}

func (v *wfValidator) checkPolicy(path string, body *api.PolicyBody) {
	if body == nil || v.ctx.Policy == nil {
		return
	}
	for section, m := range map[string]map[string]any{"mandatory": body.Mandatory, "defaults": body.Defaults} {
		if _, err := v.ctx.Policy.Flatten(m); err != nil {
			var fe *policy.FieldError
			if errors.As(err, &fe) {
				v.addf(path+"."+section+"."+fe.Field, "%s", fe.Reason)
				continue
			}
			v.addf(path+"."+section, "%v", err)
		}
	}
}

func (v *wfValidator) template(path, s string, env *expr.Env) {
	if _, err := env.ParseTemplate(s); err != nil {
		v.addf(path, "%v", err)
	}
}

// templatesIn compiles templates in every string inside an action's arguments.
func (v *wfValidator) templatesIn(path string, val any, env *expr.Env) {
	switch t := val.(type) {
	case string:
		v.template(path, t, env)
	case map[string]any:
		for k, x := range t {
			v.templatesIn(path+"."+k, x, env)
		}
	case []any:
		for i, x := range t {
			v.templatesIn(fmt.Sprintf("%s[%d]", path, i), x, env)
		}
	}
}
