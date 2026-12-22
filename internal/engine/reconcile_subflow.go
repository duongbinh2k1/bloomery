package engine

import (
	"fmt"
	"maps"
	"slices"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// stepSubflow runs another workflow as a child run (ADR 0044). The child
// is created in the decision that starts the node, from the workflow
// frozen in this run's snapshot; the node finishes with the child.
func (b *builder) stepSubflow(n Node, spec api.Node) error {
	switch n.Status {
	case NodeReady:
		b.startSubflow(n, spec)
		return nil
	case NodeRunning:
	default:
		return nil
	}
	child, ok := b.childOf(n.ID)
	if !ok {
		return fmt.Errorf("run %s: subflow node %s/%d has no child run", b.st.Run.ID, n.Key, n.Visit)
	}
	switch child.Status {
	case RunSucceeded:
		b.succeed(n, orEmpty(child.Outputs), false)
		return b.next(n, spec)
	case RunFailed, RunCanceled:
		msg := fmt.Sprintf("child run %s %s", child.ID, child.Status)
		if child.Error != nil {
			msg += fmt.Sprintf(": %s: %s", child.Error.Code, child.Error.Message)
		}
		b.failNode(n, &Error{Code: ErrCodeSubflowFailed, Message: msg})
	}
	return nil
}

func (b *builder) startSubflow(n Node, spec api.Node) {
	frozen, ok := b.snap.Subflows[spec.Workflow]
	if !ok {
		b.failNode(n, &Error{Code: ErrCodeSubflowFailed, Message: fmt.Sprintf("workflow %q is not frozen in the run snapshot", spec.Workflow)})
		return
	}
	eff, perr := b.nodePolicy(n, spec)
	if perr != nil {
		b.failNode(n, perr)
		return
	}
	bg := b.budgetFor(n, policyView(eff.Values))
	if bg.exceeded() {
		b.blockBudget(n, bg, false)
		return
	}
	inputs, e := b.subflowInputs(n, spec, frozen.Snapshot.Spec.Inputs)
	if e != nil {
		b.failNode(n, e)
		return
	}
	snap := frozen.Snapshot
	snap.BaseCommit = b.headCommit()
	snap.Source = b.snap.Source
	snap.UntrustedInputs = nil
	if api.UntrustedRunSource(snap.Source) {
		snap.UntrustedInputs = slices.Sorted(maps.Keys(inputs))
	}
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeRunning, Start: true})
	b.d.StartRuns = append(b.d.StartRuns, ChildRunSpec{NodeID: n.ID, Workflow: spec.Workflow, WorkflowRevID: frozen.WorkflowRevID,
		Snapshot: snap, Inputs: inputs, TriggeredBy: n.TriggeredBy, BudgetUSD: childBudget(bg, snap)})
}

// subflowInputs renders the node's `with` into the inputs the called
// workflow declares. A template renders to text, so the text of an input
// that is not a string is read as JSON.
func (b *builder) subflowInputs(n Node, spec api.Node, declared map[string]api.InputSpec) (map[string]any, *Error) {
	vars, inputs := b.vars(n), make(map[string]any, len(spec.With))
	for _, name := range slices.Sorted(maps.Keys(spec.With)) {
		v, e := b.renderValue(spec.With[name], vars)
		if e != nil {
			return nil, e
		}
		in := declared[name]
		if text, ok := v.(string); ok {
			v = in.Parse(text)
		}
		if err := in.Check(v); err != nil {
			return nil, &Error{Code: ErrCodeSubflowFailed, Message: fmt.Sprintf("input %q of workflow %q: %v", name, spec.Workflow, err)}
		}
		inputs[name] = v
	}
	return inputs, nil
}

// childBudget is the lower of what the parent may still spend on the node
// and the child's own budget.runUsdMax; nil when neither caps it.
func childBudget(bg budget, child Snapshot) *float64 {
	own, ok := policyView(child.Policy.Values).number("budget.runUsdMax")
	switch {
	case !bg.Capped && !ok:
		return nil
	case !bg.Capped:
		return &own
	case ok && own < bg.RemainingUSD:
		return &own
	default:
		v := bg.RemainingUSD
		return &v
	}
}

func (b *builder) childOf(nodeID string) (ChildRun, bool) {
	for _, c := range b.st.Children {
		if c.NodeID == nodeID {
			return c, true
		}
	}
	return ChildRun{}, false
}

// succeedRun finishes the run with its workflow's outputs (ADR 0044); an
// output that does not render fails the run.
func (b *builder) succeedRun() {
	outputs := map[string]any{}
	vars := b.vars(Node{}) // run-level scope: no item, no feedback
	for _, name := range slices.Sorted(maps.Keys(b.snap.Spec.Outputs)) {
		v, e := b.render(b.snap.Spec.Outputs[name], vars)
		if e != nil {
			b.finishRun(RunFailed, &Error{Code: e.Code, Message: fmt.Sprintf("outputs.%s: %s", name, e.Message)})
			return
		}
		outputs[name] = v
	}
	b.finishRun(RunSucceeded, nil)
	if len(outputs) > 0 {
		b.d.RunTransition.Outputs = outputs
	}
}
