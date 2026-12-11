package resource

import (
	"context"
	"fmt"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// IssueTriggers returns the project's workflows that accept issue triggers
// (ADR 0029), by workflow name.
func (s *Service) IssueTriggers(ctx context.Context, project string) (map[string]api.IssueTrigger, error) {
	q := s.store.Queries()
	scope := api.Scope{Type: api.ScopeProject, Project: project}.String()
	out := map[string]api.IssueTrigger{}
	after := [3]string{}
	for {
		page, err := q.ListResources(ctx, db.ListResourcesParams{Kind: api.KindWorkflow, Scope: scope,
			AfterKind: after[0], AfterScope: after[1], AfterName: after[2], PageSize: MaxPageSize})
		if err != nil {
			return nil, fmt.Errorf("list workflows of %s: %w", project, err)
		}
		for _, row := range page {
			spec, err := api.DecodeSpec[api.WorkflowSpec](toObject(row))
			if err != nil {
				return nil, fmt.Errorf("decode workflow %s: %w", row.Name, err)
			}
			if spec.Triggers != nil && spec.Triggers.Issue != nil {
				out[row.Name] = *spec.Triggers.Issue
			}
		}
		if len(page) < MaxPageSize {
			return out, nil
		}
		last := page[len(page)-1]
		after = [3]string{last.Kind, last.Scope, last.Name}
	}
}
