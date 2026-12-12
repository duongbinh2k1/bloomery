package runnerapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// KnowledgeSearcher answers knowledge searches with a principal's
// permissions; *knowledge.Service satisfies it.
type KnowledgeSearcher interface {
	Search(ctx context.Context, actor string, q knowledge.Query) ([]knowledge.Passage, error)
	All(ctx context.Context, actor string, q knowledge.AllQuery) (knowledge.AllResult, error)
	Document(ctx context.Context, actor string, q knowledge.DocumentQuery) ([]knowledge.Passage, bool, error)
}

// KnowledgeResult is the passages of one JobSpec query. For an all query
// (ADR 0052) Query is empty, Sources are what it read and Omitted counts
// the documents past its byte limit.
type KnowledgeResult struct {
	Query    string
	Passages []knowledge.Passage
	All      bool
	Sources  []string
	Omitted  int
}

// taskKnowledge is the part of a JobSpec FetchKnowledge reads.
type taskKnowledge struct {
	Policy    map[string]any `json:"policy"`
	Knowledge *struct {
		Queries []struct {
			Query   string   `json:"query"`
			Sources []string `json:"sources"`
			K       int      `json:"k"`
			All     bool     `json:"all"`
		} `json:"queries"`
		Search *struct {
			Sources []string `json:"sources"`
		} `json:"search"`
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
	run, err := s.knowledgeRun(ctx, taskID, t)
	if err != nil {
		return nil, err
	}
	out := make([]KnowledgeResult, 0, len(spec.Knowledge.Queries))
	for _, q := range spec.Knowledge.Queries {
		if q.All {
			res, err := s.opts.Knowledge.All(ctx, run.TriggeredBy, knowledge.AllQuery{
				Project: run.Project, Sources: q.Sources, TaskPolicy: orEmptyPolicy(spec.Policy)})
			if err != nil {
				return nil, fmt.Errorf("knowledge of %v: %w", q.Sources, err)
			}
			out = append(out, KnowledgeResult{Passages: res.Passages, All: true, Sources: q.Sources, Omitted: res.Omitted})
			continue
		}
		ps, err := s.opts.Knowledge.Search(ctx, run.TriggeredBy, knowledge.Query{
			Project: run.Project, Text: q.Query, Sources: q.Sources, Limit: q.K, TaskPolicy: orEmptyPolicy(spec.Policy)})
		if err != nil {
			return nil, fmt.Errorf("knowledge query %q: %w", q.Query, err)
		}
		out = append(out, KnowledgeResult{Query: q.Query, Passages: ps})
	}
	return out, nil
}

// knowledgeRun loads the run a knowledge call reads for: its principal
// and project.
func (s *Service) knowledgeRun(ctx context.Context, taskID string, t db.Task) (db.Run, error) {
	if s.opts.Knowledge == nil {
		return db.Run{}, resource.Reject("task/"+taskID, resource.ReasonInvalid, "knowledge", "this server has no knowledge sources configured")
	}
	run, err := s.store.Queries().GetRun(ctx, t.RunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Run{}, fmt.Errorf("run of task %s: %w", taskID, resource.ErrNotFound)
	}
	if err != nil {
		return db.Run{}, fmt.Errorf("load run: %w", err)
	}
	return run, nil
}

// onDemand checks that the leased task may search on demand and returns
// its JobSpec and run.
func (s *Service) onDemand(ctx context.Context, r Runner, taskID, leaseID string) (taskKnowledge, db.Run, error) {
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return taskKnowledge{}, db.Run{}, err
	}
	var spec taskKnowledge
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return spec, db.Run{}, fmt.Errorf("decode jobspec: %w", err)
	}
	if spec.Knowledge == nil || spec.Knowledge.Search == nil {
		return spec, db.Run{}, resource.Reject("task/"+taskID, resource.ReasonForbidden, "knowledge", "the task's node does not declare context.knowledgeSearch")
	}
	run, err := s.knowledgeRun(ctx, taskID, t)
	return spec, run, err
}

// searchSources is what one on-demand call may read: the requested
// sources, which must be among the JobSpec's when it names any.
func searchSources(taskID string, allowed, requested []string) ([]string, error) {
	if len(requested) == 0 {
		return allowed, nil
	}
	for _, src := range requested {
		if len(allowed) > 0 && !slices.Contains(allowed, src) {
			return nil, resource.Reject("task/"+taskID, resource.ReasonForbidden, "sources", "knowledge source %q is not in the node's context.knowledgeSearch.sources %v", src, allowed)
		}
	}
	return requested, nil
}

// SearchKnowledgeForTask is an agent's on-demand search (ADR 0026 step
// C): allowed only when the leased task's JobSpec declares it, within its
// sources, as the run's principal, under knowledge.requirePinned.
func (s *Service) SearchKnowledgeForTask(ctx context.Context, r Runner, taskID, leaseID, query string, sources []string, limit int) ([]knowledge.Passage, error) {
	spec, run, err := s.onDemand(ctx, r, taskID, leaseID)
	if err != nil {
		return nil, err
	}
	srcs, err := searchSources(taskID, spec.Knowledge.Search.Sources, sources)
	if err != nil {
		return nil, err
	}
	if limit > api.MaxNodeKnowledgePassages {
		limit = api.MaxNodeKnowledgePassages
	}
	return s.opts.Knowledge.Search(ctx, run.TriggeredBy, knowledge.Query{Project: run.Project, Text: query, Sources: srcs,
		Limit: limit, TaskPolicy: orEmptyPolicy(spec.Policy), OnDemand: true})
}

// GetKnowledgeDocument reads one document whole for an agent, on the
// terms of SearchKnowledgeForTask.
func (s *Service) GetKnowledgeDocument(ctx context.Context, r Runner, taskID, leaseID, source, docID string) ([]knowledge.Passage, bool, error) {
	spec, run, err := s.onDemand(ctx, r, taskID, leaseID)
	if err != nil {
		return nil, false, err
	}
	if _, err := searchSources(taskID, spec.Knowledge.Search.Sources, []string{source}); err != nil {
		return nil, false, err
	}
	return s.opts.Knowledge.Document(ctx, run.TriggeredBy, knowledge.DocumentQuery{Project: run.Project, Source: source,
		DocID: docID, TaskPolicy: orEmptyPolicy(spec.Policy)})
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
