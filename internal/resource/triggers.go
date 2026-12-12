package resource

import (
	"context"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// IssueTriggers returns the workflows of project that accept issue triggers
// (ADR 0029), by workflow name. Pack workflows count (ADR 0031).
func (s *Service) IssueTriggers(ctx context.Context, project string) (map[string]api.IssueTrigger, error) {
	wfs, err := s.ListWorkflows(ctx, project)
	if err != nil {
		return nil, err
	}
	out := map[string]api.IssueTrigger{}
	for _, w := range wfs {
		if w.Spec.Triggers != nil && w.Spec.Triggers.Issue != nil {
			out[w.Name] = *w.Spec.Triggers.Issue
		}
	}
	return out, nil
}
