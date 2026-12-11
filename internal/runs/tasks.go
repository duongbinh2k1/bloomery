package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Log page sizes.
const (
	DefaultLogLimit = 500
	MaxLogLimit     = 1000
)

// TaskView is a task with its decoded error and commit.
type TaskView struct {
	Row    db.Task
	Error  *engine.Error
	Commit string
}

// ListTasks returns the run's tasks; anyone who may read the run may.
func (s *Service) ListTasks(ctx context.Context, actor, runID string) ([]TaskView, error) {
	v, err := s.GetRun(ctx, actor, runID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ListTasks(ctx, v.Row.ID)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	out := make([]TaskView, 0, len(rows))
	for _, r := range rows {
		tv := TaskView{Row: r}
		if len(r.Error) > 0 {
			var e engine.Error
			if json.Unmarshal(r.Error, &e) == nil {
				tv.Error = &e
			}
		}
		var res struct {
			Commit string `json:"commit"`
		}
		if len(r.Result) > 0 && json.Unmarshal(r.Result, &res) == nil {
			tv.Commit = res.Commit
		}
		out = append(out, tv)
	}
	return out, nil
}

// TaskLogs returns up to limit log chunks of a task of the run after seq.
func (s *Service) TaskLogs(ctx context.Context, actor, runID, taskID string, afterSeq int64, limit int32) ([]db.TaskLog, error) {
	v, err := s.GetRun(ctx, actor, runID)
	if err != nil {
		return nil, err
	}
	tid, err := engine.ParseID(taskID)
	if err != nil {
		return nil, reject("run/"+runID, resource.ReasonInvalid, "task_id", "%v", err)
	}
	t, err := s.store.Queries().GetTask(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && t.RunID != v.Row.ID) {
		return nil, notFound("task " + taskID)
	}
	if err != nil {
		return nil, fmt.Errorf("load task: %w", err)
	}
	switch {
	case limit <= 0:
		limit = DefaultLogLimit
	case limit > MaxLogLimit:
		limit = MaxLogLimit
	}
	rows, err := s.store.Queries().ListTaskLogs(ctx, db.ListTaskLogsParams{TaskID: tid, Seq: afterSeq, Limit: limit})
	if err != nil {
		return nil, fmt.Errorf("list task logs: %w", err)
	}
	return rows, nil
}

// GraphEdge is one arrow of the workflow graph.
type GraphEdge struct{ From, To, Kind string }

// Graph returns the workflow's nodes (sorted) and edges, as frozen in the
// run's snapshot.
func Graph(spec api.WorkflowSpec) (start string, nodes []api.Node, keys []string, edges []GraphEdge) {
	for k := range spec.Nodes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		n := spec.Nodes[k]
		nodes = append(nodes, n)
		add := func(to, kind string) {
			if to != "" {
				edges = append(edges, GraphEdge{From: k, To: to, Kind: kind})
			}
		}
		add(n.Next, "next")
		add(n.Then, "then")
		add(n.Else, "else")
		if n.OnReject != nil {
			add(n.OnReject.Goto, "reject")
		}
	}
	return spec.Start, nodes, keys, edges
}
