package metrics

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// Inventory item kinds (ADR 0049).
const (
	KindHarness = "harness"
	KindModel   = "model"
	KindSkill   = "skill"
	KindMCP     = "mcp"
)

// InventoryItem is one harness, model, Skill or MCP server a project's
// tasks used in the period, as their attestations name it.
type InventoryItem struct {
	Project, Kind, Name string
	// Version is the harness version, or the digest of a Skill bundle or
	// McpServer spec; empty for models.
	Version string
	// Providers serve a model, as the gateway reported them; sorted.
	Providers []string
	// Source is where a Skill bundle was fetched from, or an MCP server's
	// image or URL, as attested; empty when unknown (ADR 0076).
	Source              string
	Tasks, Runs         int64
	FirstUsed, LastUsed time.Time
	// Approvals of a Skill or MCP digest, oldest first.
	Approvals []InventoryApproval
}

// InventoryApproval is one approval of a Skill bundle or McpServer spec.
type InventoryApproval struct {
	Scope, By string
	At        time.Time
}

// Inventory lists the AI the task attestations created in [f.Since,
// f.Until) name. f.Workflow and f.Pack are not supported: the register is
// per project. Authorization is that of Process.
func (s *Service) Inventory(ctx context.Context, actor string, f Filter) ([]InventoryItem, error) {
	if f.Workflow != "" || f.Pack != "" {
		return nil, fmt.Errorf("the inventory is filtered by project and period only: %w", ErrInvalid)
	}
	if err := s.authorize(ctx, actor, f.Project); err != nil {
		return nil, err
	}
	since, until, err := period(f)
	if err != nil {
		return nil, err
	}
	q := s.store.Queries()
	rows, err := q.AIInventory(ctx, db.AIInventoryParams{PredicateType: evidence.TaskPredicateType, Project: f.Project,
		Since: pgtype.Timestamptz{Time: since, Valid: true}, Until: pgtype.Timestamptz{Time: until, Valid: true}})
	if err != nil {
		return nil, fmt.Errorf("inventory: %w", err)
	}
	var skills, mcps []string
	items := make([]InventoryItem, 0, len(rows))
	for _, r := range rows {
		it := InventoryItem{Project: r.Project, Kind: r.Kind, Name: r.Name, Version: r.Version, Source: r.Source,
			Tasks: r.Tasks, Runs: r.Runs, FirstUsed: r.FirstUsed.Time, LastUsed: r.LastUsed.Time}
		if r.Providers != "" {
			it.Providers = strings.Split(r.Providers, ",")
		}
		switch r.Kind {
		case KindSkill:
			skills = append(skills, r.Version)
		case KindMCP:
			mcps = append(mcps, r.Version)
		}
		items = append(items, it)
	}
	if len(skills)+len(mcps) == 0 {
		return items, nil
	}
	approvals, err := q.InventoryApprovals(ctx, db.InventoryApprovalsParams{SkillDigests: skills, McpDigests: mcps})
	if err != nil {
		return nil, fmt.Errorf("inventory approvals: %w", err)
	}
	type key struct{ kind, name, digest string }
	byKey := map[key][]InventoryApproval{}
	for _, a := range approvals {
		k := key{a.Kind, a.Name, a.Digest}
		byKey[k] = append(byKey[k], InventoryApproval{Scope: a.Scope, By: a.ApprovedBy, At: a.ApprovedAt.Time})
	}
	for i := range items {
		items[i].Approvals = byKey[key{items[i].Kind, items[i].Name, items[i].Version}]
	}
	return items, nil
}

// period is f's [since, until) with an open end made concrete.
func period(f Filter) (time.Time, time.Time, error) {
	since, until := f.Since, f.Until
	if until.IsZero() {
		until = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if !since.Before(until) {
		return since, until, fmt.Errorf("since must be before until: %w", ErrInvalid)
	}
	return since, until, nil
}
