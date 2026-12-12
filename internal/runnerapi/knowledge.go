package runnerapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
)

// KnowledgeSearcher answers knowledge searches with a principal's
// permissions; *knowledge.Service satisfies it.
type KnowledgeSearcher interface {
	Search(ctx context.Context, actor string, q knowledge.Query) ([]knowledge.Passage, error)
}

// KnowledgeResult is the passages of one JobSpec query.
type KnowledgeResult struct {
	Query    string
	Passages []knowledge.Passage
}

// taskKnowledge is the part of a JobSpec FetchKnowledge reads.
type taskKnowledge struct {
	Policy    map[string]any `json:"policy"`
	Knowledge *struct {
		Queries []struct {
			Query   string   `json:"query"`
			Sources []string `json:"sources"`
			K       int      `json:"k"`
		} `json:"queries"`
	} `json:"knowledge"`
}

// FetchKnowledge resolves the leased task's knowledge queries (ADR 0026):
// only the queries frozen in its JobSpec, searched as the run's principal
// in the run's project, narrowed by the task's frozen policy. A runner
// cannot search anything else through this call.
func (s *Service) FetchKnowledge(ctx context.Context, r Runner, taskID, leaseID string) ([]KnowledgeResult, error) {
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return nil, err
	}
	var spec taskKnowledge
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return nil, fmt.Errorf("decode jobspec: %w", err)
	}
	if spec.Knowledge == nil || len(spec.Knowledge.Queries) == 0 {
		return []KnowledgeResult{}, nil
	}
	if s.opts.Knowledge == nil {
		return nil, resource.Reject("task/"+taskID, resource.ReasonInvalid, "knowledge", "this server has no knowledge sources configured")
	}
	run, err := s.store.Queries().GetRun(ctx, t.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("run of task %s: %w", taskID, resource.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("load run: %w", err)
	}
	out := make([]KnowledgeResult, 0, len(spec.Knowledge.Queries))
	for _, q := range spec.Knowledge.Queries {
		ps, err := s.opts.Knowledge.Search(ctx, run.TriggeredBy, knowledge.Query{
			Project: run.Project, Text: q.Query, Sources: q.Sources, Limit: q.K, TaskPolicy: orEmptyPolicy(spec.Policy)})
		if err != nil {
			return nil, fmt.Errorf("knowledge query %q: %w", q.Query, err)
		}
		out = append(out, KnowledgeResult{Query: q.Query, Passages: ps})
	}
	return out, nil
}

// orEmptyPolicy keeps a JobSpec without policy values from skipping the
// task-policy check: an empty map applies no limits but is still a task
// policy.
func orEmptyPolicy(p map[string]any) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	return p
}
