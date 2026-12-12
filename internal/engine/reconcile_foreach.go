package engine

import (
	"fmt"
	"math"
	"sort"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// MaxForeachItems bounds the children of one foreach visit.
const MaxForeachItems = 100

// ChildBranch is the branch of a foreach child (DESIGN §18.1, ADR 0020). It
// is a sibling of the run branch, not under it: git cannot hold both
// refs/heads/x and refs/heads/x/y.
func ChildBranch(runBranch, key string, visit, index int) string {
	return fmt.Sprintf("%s-%s-%d-%d", runBranch, key, visit, index)
}

// stepForeach runs a foreach node (DESIGN §8.2): it evaluates items, spawns
// one child per item (at most maxParallel active at once), and once every
// child succeeded integrates their branches into the run branch.
func (b *builder) stepForeach(n Node, spec api.Node) error {
	switch n.Status {
	case NodeReady:
		return b.startForeach(n, spec)
	case NodeRunning:
	default:
		return nil
	}
	kids := b.children(n)
	limit := maxParallel(spec, len(kids))
	active := 0
	for _, k := range kids {
		if k.Status != NodePending && k.Status.Active() {
			active++
		}
	}
	done := 0
	for _, k := range kids {
		switch {
		case k.Status == NodePending && active < limit:
			b.transition(NodeTransition{NodeID: k.ID, Version: k.Version, To: NodeReady})
			active++
		case k.Status == NodeSucceeded:
			done++
		}
	}
	if done < len(kids) {
		return nil // a failed child fails the run itself
	}
	t, ok := b.latestTask(n.ID)
	if !ok {
		place, e := b.placement(spec, policyView(b.snap.Policy.Values))
		if e != nil {
			b.failNode(n, e)
			return nil
		}
		j, e := b.integrateJob(n, spec, kids)
		if e != nil {
			b.failNode(n, e)
			return nil
		}
		j.spec["runner"] = place.section()
		b.d.EnqueueTasks = append(b.d.EnqueueTasks, TaskSpec{
			NodeID: n.ID, Kind: TaskKindIntegrate, Attempt: 1,
			IdempotencyKey: fmt.Sprintf("%s/%s/integrate/1", b.st.Run.ID, n.ID), JobSpec: j.spec,
			ReqHarness: j.reqHarness, ReqIsolation: requiredIsolation(j.spec), Pool: place.pool, ReqLabels: place.labels,
		})
		return nil
	}
	switch t.Status {
	case TaskSucceeded:
		out := map[string]any{"items": n.Outputs["items"], "results": childResults(kids)}
		for k, v := range t.Outputs {
			out[k] = v
		}
		b.succeed(n, out, false)
		return b.next(n, spec)
	case TaskFailed:
		b.failNode(n, taskFailure(t, "integrate failed"))
	case TaskCanceled:
		b.failNode(n, &Error{Code: ErrCodeTaskCanceled, Message: "integrate task was canceled"})
	}
	return nil
}

func (b *builder) startForeach(n Node, spec api.Node) error {
	prg, err := b.r.nodeEnv.Compile(spec.Items)
	if err != nil {
		b.failNode(n, &Error{Code: ErrCodeExpression, Message: err.Error()})
		return nil
	}
	items, err := prg.EvalList(b.vars(n))
	if err != nil {
		b.failNode(n, &Error{Code: ErrCodeExpression, Message: err.Error()})
		return nil
	}
	if len(items) > MaxForeachItems {
		b.failNode(n, &Error{Code: ErrCodeNodeFailed,
			Message: fmt.Sprintf("foreach %q has %d items; at most %d are allowed", n.Key, len(items), MaxForeachItems)})
		return nil
	}
	if len(items) == 0 {
		b.succeed(n, map[string]any{"items": []any{}, "results": []any{}}, true)
		return b.next(n, spec)
	}
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeRunning, Start: true,
		Outputs: map[string]any{"items": items}})
	limit := maxParallel(spec, len(items))
	for i := range items {
		b.d.CreateNodes = append(b.d.CreateNodes, NodeSpawn{Key: n.Key, Visit: n.Visit, Type: spec.Template.Type,
			Feedback: n.Feedback, TriggeredBy: n.TriggeredBy, ItemIndex: &i, ParentID: n.ID, Pending: i >= limit})
	}
	return nil
}

// taskFailure is the node error for a failed task: task_failed with the
// task's message, keeping the codes a workflow author needs to tell apart.
func taskFailure(t Task, fallback string) *Error {
	e := &Error{Code: ErrCodeTaskFailed, Message: fallback}
	if t.Error != nil {
		e.Message = t.Error.Message
		switch t.Error.Code {
		case ErrCodeMergeConflict, ErrCodeBaseMoved:
			e.Code = t.Error.Code
		}
	}
	return e
}

func maxParallel(spec api.Node, n int) int {
	if spec.MaxParallel > 0 && spec.MaxParallel < n {
		return spec.MaxParallel
	}
	return n
}

// children are the foreach node's children in item order.
func (b *builder) children(parent Node) []Node {
	var out []Node
	for _, n := range b.st.Nodes {
		if n.ParentID == parent.ID {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return *out[i].ItemIndex < *out[j].ItemIndex })
	return out
}

func (b *builder) parentOf(n Node) (Node, bool) {
	for _, p := range b.st.Nodes {
		if p.ID == n.ParentID {
			return p, true
		}
	}
	return Node{}, false
}

// item is the child's item from its parent's outputs.
func (b *builder) item(n Node) any {
	p, ok := b.parentOf(n)
	if !ok {
		return nil
	}
	items, _ := p.Outputs["items"].([]any)
	if i := *n.ItemIndex; i >= 0 && i < len(items) {
		return items[i]
	}
	return nil
}

func childResults(kids []Node) []any {
	out := make([]any, len(kids))
	for i, k := range kids {
		out[i] = orEmpty(k.Outputs)
	}
	return out
}

// integrateJob is the JobSpec of a foreach's integrate task: merge the
// children's branches into the run branch in item order, let the
// template's agent resolve conflicts under agentFix (ADR 0047) and, when
// the workflow or policy asks, run the checks on the merged commit before
// it is pushed (ADR 0045).
func (b *builder) integrateJob(n Node, spec api.Node, kids []Node) (job, *Error) {
	branches := make([]any, len(kids))
	for i, k := range kids {
		branches[i] = ChildBranch(b.st.Run.Branch, k.Key, k.Visit, *k.ItemIndex)
	}
	strategy, onConflict := "sequential", api.OnConflictFail
	if in := spec.Integrate; in != nil {
		if in.Strategy != "" {
			strategy = in.Strategy
		}
		if in.OnConflict != "" {
			onConflict = in.OnConflict
		}
	}
	eff, e := b.nodePolicy(n, spec)
	if e != nil {
		return job{}, e
	}
	pv := policyView(eff.Values)
	repo := b.snap.Repo
	j := job{spec: map[string]any{
		"runId": b.st.Run.ID, "nodeKey": n.Key, "visit": int64(n.Visit), "attempt": int64(1), "kind": TaskKindIntegrate,
		"repo": map[string]any{
			"provider": repo.Provider, "url": repo.URL, "defaultBranch": repo.DefaultBranch,
			"baseCommit": b.snap.BaseCommit, "baseRef": b.st.Run.Branch, "pushRef": b.st.Run.Branch,
			"onBaseMoved": b.onBaseMoved(),
		},
		"timeouts":  map[string]any{"taskMinutes": pv.int("task.timeoutMinutes", DefaultTaskMinutes)},
		"evidence":  map[string]any{"required": pv.bool("evidence.required")},
		"integrate": map[string]any{"strategy": strategy, "onConflict": onConflict, "branches": branches},
	}}
	verify := (spec.Integrate != nil && spec.Integrate.Verify) || pv.bool("verify.afterIntegrate")
	agentFix := onConflict == api.OnConflictAgentFix
	if !verify && !agentFix {
		return j, nil
	}
	checks := b.checksSection(pv)
	checks["enabled"], checks["maxFixRounds"] = verify, int64(0)
	j.spec["verify"] = checks
	// The children's sandbox and data, without their artifacts: the merged
	// commit is checked, not produced.
	where := api.Node{Sandbox: spec.Template.Sandbox, DataPlan: spec.Template.DataPlan}
	if e := b.workspaceSections(j, where, pv); e != nil {
		return job{}, e
	}
	if agentFix {
		if e := b.conflictFixer(&j, n, *spec.Template, pv); e != nil {
			return job{}, e
		}
	}
	return j, nil
}

// conflictFixer adds the template's agent, with the fixed conflict
// prompt, to an integrate JobSpec (ADR 0047). The agent may not touch
// protected paths: a merge has no review step. With the budget spent the
// runner leaves conflicts unresolved: a foreach is not blocked midway.
func (b *builder) conflictFixer(j *job, n Node, template api.Node, pv policyView) *Error {
	agent, harness, e := b.agentSection(template, pv, ConflictFixPrompt)
	if e != nil {
		return e
	}
	j.spec["agent"], j.reqHarness = agent, harness
	protected := []string{}
	if b.snap.Verify != nil {
		protected = nonNil(b.snap.Verify.ProtectedPaths)
	}
	fromPolicy, _ := pv.list("verify.protectedPaths")
	v := j.spec["verify"].(map[string]any)
	v["protectedPaths"], v["onProtectedChange"], v["reviewRoles"] = toAny(unionSorted(protected, fromPolicy)), ProtectedChangeFail, []any{}
	if bg := b.budgetFor(n, pv); bg.Capped {
		j.spec["budget"] = map[string]any{"maxUsd": math.Round(max(bg.RemainingUSD, 0)*1e6) / 1e6}
	}
	return nil
}

// ConflictFixPrompt is what the agent resolving an integrate conflict is
// asked (ADR 0047); the runner adds the branch and the conflicting files.
const ConflictFixPrompt = "Git is merging a branch built in parallel into this run's branch, and the merge conflicts. " +
	"Resolve every conflict in the files listed below: keep the intent of both sides, remove all conflict markers, " +
	"and leave the code building and its tests passing. Change other files only where the resolution needs it. " +
	"Do not run git: the merge is committed for you."
