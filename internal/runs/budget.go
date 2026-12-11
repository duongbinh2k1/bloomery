package runs

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// EventBudgetRaised is emitted when an owner raises a ceiling.
const EventBudgetRaised = "dev.bloomery.budget.raised"

// MaxBudgetUSD bounds a raised ceiling when no mandatory ceiling applies.
const MaxBudgetUSD = 1_000_000

// RaiseBudget sets the ceiling of nodeKey's active visit, or of the run when
// nodeKey is empty, to usd (DESIGN §16.2). The new ceiling may not exceed
// the mandatory one and must leave something to spend. Nodes blocked(budget)
// become ready; the reconciler blocks them again if another ceiling is
// still exhausted. Repeating the call with the same value is a no-op.
func (s *Service) RaiseBudget(ctx context.Context, actor, id, nodeKey string, usd float64, comment string) (View, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return View{}, reject("run", resource.ReasonInvalid, "run_id", "%v", err)
	}
	ref := "run/" + id
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 || usd > MaxBudgetUSD {
		return View{}, reject(ref, resource.ReasonInvalid, "budget_usd", "must be a positive amount up to %d", MaxBudgetUSD)
	}
	if len(comment) > MaxCommentLength {
		return View{}, reject(ref, resource.ReasonInvalid, "comment", "must be at most %d characters", MaxCommentLength)
	}
	usd = math.Round(usd*1e6) / 1e6
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		row, snap, st, err := lockedRun(ctx, q, runID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, actor, authz.ActionRunBudget, row.Project, row.TriggeredBy); err != nil {
			return err
		}
		if engine.RunStatus(row.Status).Terminal() {
			return reject(ref, resource.ReasonConflict, "run_id", "run is %s", row.Status)
		}
		var amount pgtype.Numeric
		if err := amount.Scan(fmt.Sprintf("%.6f", usd)); err != nil {
			return fmt.Errorf("encode budget: %w", err)
		}
		data := map[string]any{"runId": id, "budgetUsd": usd, "comment": comment}
		if nodeKey == "" {
			if err := checkRaise(ref, "budget.runUsdMax", mandatoryCap(snap, "budget.runUsdMax", nil), usd, st.Run.CostUSD, st.Run.BudgetUSD); err != nil {
				return err
			}
			if st.Run.BudgetUSD != nil && *st.Run.BudgetUSD == usd {
				return nil
			}
			if err := q.SetRunBudget(ctx, db.SetRunBudgetParams{BudgetUsd: amount, ID: runID}); err != nil {
				return fmt.Errorf("set run budget: %w", err)
			}
			if err := q.UnblockBudgetNodes(ctx, runID); err != nil {
				return fmt.Errorf("unblock nodes: %w", err)
			}
		} else {
			node, ok := activeVisit(st, nodeKey)
			if !ok {
				return reject(ref, resource.ReasonConflict, "node_key", "node %q has no active visit", nodeKey)
			}
			spec := snap.Spec.Nodes[nodeKey]
			if err := checkRaise(ref, "budget.nodeUsdMax", mandatoryCap(snap, "budget.nodeUsdMax", spec.Policy), usd, node.CostUSD, node.BudgetUSD); err != nil {
				return err
			}
			if node.BudgetUSD != nil && *node.BudgetUSD == usd {
				return nil
			}
			if err := q.SetNodeBudget(ctx, db.SetNodeBudgetParams{BudgetUsd: amount, ID: mustUUID(node.ID)}); err != nil {
				return fmt.Errorf("set node budget: %w", err)
			}
			data["node"], data["visit"] = nodeKey, node.Visit
		}
		return record(ctx, q, row, actor, "run.budget.raise", EventBudgetRaised, data, s.now())
	})
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, runID)
}

// checkRaise refuses a ceiling above the mandatory one (never clamped
// silently, DESIGN §10) or one that leaves nothing to spend.
func checkRaise(ref, field string, ceiling *float64, usd, cost float64, current *float64) error {
	if ceiling != nil && usd > *ceiling {
		return reject(ref, resource.ReasonForbidden, "budget_usd", "$%.2f is above the mandatory %s of $%.2f", usd, field, *ceiling)
	}
	if usd <= cost && (current == nil || *current != usd) {
		return reject(ref, resource.ReasonInvalid, "budget_usd", "$%.2f leaves nothing to spend: $%.2f is already spent", usd, cost)
	}
	return nil
}

// mandatoryCap is the tightest mandatory value of field over the run's
// policy layers plus the node's own layer, if any.
func mandatoryCap(snap engine.Snapshot, field string, node *api.PolicyBody) *float64 {
	var out *float64
	take := func(v any) {
		if f, ok := v.(float64); ok && (out == nil || f < *out) {
			out = &f
		}
	}
	take(snap.Policy.Mandatory[field])
	if node != nil {
		take(lookup(node.Mandatory, field))
	}
	return out
}

// lookup reads a dotted path from nested policy values.
func lookup(m map[string]any, path string) any {
	var cur any = m
	for _, part := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[part]
	}
	return cur
}

// activeVisit is the latest visit of key that has not finished.
func activeVisit(st engine.RunState, key string) (engine.Node, bool) {
	var best engine.Node
	found := false
	for _, n := range st.Nodes {
		if n.Key == key && n.Status.Active() && (!found || n.Visit > best.Visit) {
			best, found = n, true
		}
	}
	return best, found
}
