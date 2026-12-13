package engine

import (
	"fmt"
	"math"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// budget is what an agent task may still spend (DESIGN §16.2).
type budget struct {
	// Capped is false when neither a node nor a run ceiling applies.
	Capped bool
	// RemainingUSD = min(nodeCap − nodeCost, runCap − runCost) over the set caps.
	RemainingUSD float64
	NodeCapUSD   *float64
	RunCapUSD    *float64
}

// exceeded reports a capped budget with nothing left.
func (b budget) exceeded() bool { return b.Capped && b.RemainingUSD <= 0 }

// budgetFor computes n's budget. A raised ceiling (Node.BudgetUSD,
// Run.BudgetUSD) replaces the policy value; costs are what completed tasks
// were charged.
func (b *builder) budgetFor(n Node, pv policyView) budget {
	var out budget
	out.RemainingUSD = math.Inf(1)
	limit := func(raised *float64, key string, cost float64) *float64 {
		c := raised
		if c == nil {
			if v, ok := pv.number(key); ok {
				c = &v
			}
		}
		if c != nil {
			out.Capped = true
			out.RemainingUSD = min(out.RemainingUSD, *c-cost)
		}
		return c
	}
	nodeCost, raised := b.nodeSpend(n.Key)
	out.NodeCapUSD = limit(raised, "budget.nodeUsdMax", nodeCost)
	out.RunCapUSD = limit(b.st.Run.BudgetUSD, "budget.runUsdMax", b.st.Run.CostUSD)
	if !out.Capped {
		out.RemainingUSD = 0
	}
	return out
}

// nodeSpend sums what every visit of key was charged: a node sent back by
// a gate or a rejection keeps its spending. The raised ceiling is that of
// the latest visit that has one.
func (b *builder) nodeSpend(key string) (cost float64, raised *float64) {
	visit := 0
	for _, n := range b.st.Nodes {
		if n.Key != key {
			continue
		}
		cost += n.CostUSD
		if n.BudgetUSD != nil && n.Visit > visit {
			raised, visit = n.BudgetUSD, n.Visit
		}
	}
	return cost, raised
}

// budgetStopped blocks n on its budget when its agent task failed because
// the budget ran out, so the owner can raise it and the node runs again
// instead of failing the run (ADR 0073). The budget ran out when the
// runner reports the gateway's refusal of the task's key (code
// budget_exceeded) or when the recorded spend already reaches a ceiling.
// The refusal counts even while the recorded spend is below the ceiling:
// a gateway's usage settles after the task (ADR 0066).
func (b *builder) budgetStopped(n Node, spec api.Node, t Task) bool {
	if spec.Type != api.NodeAgent {
		return false
	}
	eff, perr := b.nodePolicy(n, spec)
	if perr != nil {
		return false
	}
	bg := b.budgetFor(n, policyView(eff.Values))
	refused := t.Error != nil && t.Error.Code == ErrCodeBudget
	if !bg.Capped || (!refused && !bg.exceeded()) {
		return false
	}
	b.blockBudget(n, bg, refused)
	return true
}

// usd formats an amount in cents, or to a hundredth of a cent below one
// cent, so a small ceiling does not read as $0.00.
func usd(v float64) string {
	if v != 0 && math.Abs(v) < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// blockBudget moves a ready node, or one whose task the gateway stopped
// (refused), to blocked(budget) and emits budget.exceeded.
func (b *builder) blockBudget(n Node, bg budget, refused bool) {
	nodeCost, _ := b.nodeSpend(n.Key)
	msg := fmt.Sprintf("budget exhausted: node spent %s", usd(nodeCost))
	if refused {
		msg = fmt.Sprintf("budget exhausted (the model gateway refused a call): node spent %s", usd(nodeCost))
	}
	if bg.NodeCapUSD != nil {
		msg += fmt.Sprintf(" of %s", usd(*bg.NodeCapUSD))
	}
	msg += fmt.Sprintf(", run spent %s", usd(b.st.Run.CostUSD))
	if bg.RunCapUSD != nil {
		msg += fmt.Sprintf(" of %s", usd(*bg.RunCapUSD))
	}
	b.transition(NodeTransition{NodeID: n.ID, Version: n.Version, To: NodeBlocked,
		Error: &Error{Code: ErrCodeBudget, Message: msg, Node: n.Key}})
	data := map[string]any{"runId": b.st.Run.ID, "node": n.Key, "visit": n.Visit,
		"nodeCostUsd": nodeCost, "runCostUsd": b.st.Run.CostUSD}
	if bg.NodeCapUSD != nil {
		data["nodeCapUsd"] = *bg.NodeCapUSD
	}
	if bg.RunCapUSD != nil {
		data["runCapUsd"] = *bg.RunCapUSD
	}
	if refused {
		data["gatewayRefused"] = true
	}
	b.event(EventBudgetExceeded, b.runSubject()+"/node/"+n.Key, data)
}
