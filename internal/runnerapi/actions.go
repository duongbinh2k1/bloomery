package runnerapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/action"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// actionTimeout bounds one action call; leases last longer, so a slow
// action finishes before the sweeper could hand it to another replica.
const actionTimeout = 45 * time.Second

// actionSpec is the part of an action task's JobSpec the worker reads.
type actionSpec struct {
	TaskID  string `json:"taskId"`
	RunID   string `json:"runId"`
	NodeKey string `json:"nodeKey"`
	Visit   int    `json:"visit"`
	Action  struct {
		Name string         `json:"name"`
		With map[string]any `json:"with"`
	} `json:"action"`
	Repo struct {
		Provider      string `json:"provider"`
		URL           string `json:"url"`
		DefaultBranch string `json:"defaultBranch"`
		PushRef       string `json:"pushRef"`
	} `json:"repo"`
}

// RunActions executes `action` tasks on the server until ctx ends (ADR
// 0012). Several replicas may run it; leases keep them apart.
func (s *Service) RunActions(ctx context.Context) {
	for ctx.Err() == nil {
		did, err := s.StepAction(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "action worker", "error", err)
		}
		if !did {
			select {
			case <-ctx.Done():
			case <-time.After(s.opts.PollInterval):
			}
		}
	}
}

// StepAction leases and runs one action task. It reports whether it found
// one.
func (s *Service) StepAction(ctx context.Context) (bool, error) {
	t, err := s.tryLease(ctx, claimer{pool: DefaultPool, kinds: []string{actionKind}})
	if err != nil || t == nil {
		return false, err
	}
	var spec actionSpec
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return true, fmt.Errorf("decode action jobspec: %w", err)
	}
	log := s.log.With("run_id", spec.RunID, "node_key", spec.NodeKey, "task_id", spec.TaskID, "action", spec.Action.Name)
	res := s.execute(ctx, spec)
	if !res.Succeeded {
		log.WarnContext(ctx, "action failed", "error", res.ErrorMessage)
	}
	status, err := s.complete(ctx, nil, audit.UUIDString(t.ID), audit.UUIDString(t.LeaseID), "action/"+audit.UUIDString(t.LeaseID),
		t.JobspecDigest, res, recordMergeRequest(spec))
	if err != nil {
		return true, fmt.Errorf("complete action task: %w", err)
	}
	log.InfoContext(ctx, "action done", "status", status)
	return true, nil
}

func (s *Service) execute(ctx context.Context, spec actionSpec) Result {
	started := s.now()
	fail := func(format string, a ...any) Result {
		return Result{ErrorCode: "action_failed", ErrorMessage: fmt.Sprintf(format, a...), StartedAt: started, FinishedAt: s.now()}
	}
	a, err := action.Builtins.New(spec.Action.Name, nil)
	if err != nil {
		return fail("%v", err)
	}
	req := action.Request{
		RunID: spec.RunID, NodeKey: spec.NodeKey, Visit: spec.Visit, With: spec.Action.With,
		Repo:      scm.RepoRef{Provider: spec.Repo.Provider, URL: spec.Repo.URL},
		RunBranch: spec.Repo.PushRef, DefaultBranch: spec.Repo.DefaultBranch,
		// Stable across retries of this task, so a retried action does not
		// create a second merge request.
		IdempotencyKey: "bloomery-task-" + spec.TaskID,
	}
	if spec.Repo.Provider != "" && s.scm != nil {
		if req.SCM, err = s.scm(spec.Repo.Provider); err != nil {
			return fail("scm provider %s: %v", spec.Repo.Provider, err)
		}
	}
	actx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	out, err := a.Execute(actx, req)
	if err != nil {
		return fail("%v", err)
	}
	return Result{Succeeded: true, Outputs: out.Outputs, StartedAt: started, FinishedAt: s.now()}
}

// recordMergeRequest stores the merge request an scm.openMergeRequest call
// returned in its `mergeRequest` output (DESIGN §18.2).
func recordMergeRequest(spec actionSpec) extraFn {
	return func(ctx context.Context, q *db.Queries, t db.Task, now time.Time) error {
		var res struct {
			Outputs struct {
				MR *struct {
					ID           string `json:"id"`
					URL          string `json:"url"`
					SourceSHA    string `json:"sourceSha"`
					SourceBranch string `json:"sourceBranch"`
					TargetBranch string `json:"targetBranch"`
				} `json:"mergeRequest"`
			} `json:"outputs"`
		}
		if err := json.Unmarshal(t.Result, &res); err != nil || res.Outputs.MR == nil {
			return nil //nolint:nilerr // not a merge request result
		}
		mr := res.Outputs.MR
		if _, err := q.InsertMergeRequest(ctx, db.InsertMergeRequestParams{RunID: t.RunID, NodeID: t.NodeID, TaskID: t.ID,
			Provider: spec.Repo.Provider, ExternalID: mr.ID, Url: mr.URL, SourceBranch: mr.SourceBranch,
			TargetBranch: mr.TargetBranch, SourceSha: mr.SourceSHA, CreatedAt: ts(now)}); err != nil {
			return fmt.Errorf("record merge request: %w", err)
		}
		return nil
	}
}
