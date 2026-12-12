package runnerapi

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// LessonRecorder records the lessons an agent proposes, in the transaction
// that completes its task (ADR 0026); *knowledge.Service satisfies it.
type LessonRecorder interface {
	Propose(ctx context.Context, q *db.Queries, t knowledge.ProposingTask, ls []knowledge.Proposal, now time.Time) error
}

// taskLessons is the JobSpec section that allows lessons.
type taskLessons struct {
	NodeKey string `json:"nodeKey"`
	Lessons *struct {
		Max       int      `json:"max"`
		AppliesTo []string `json:"appliesTo"`
	} `json:"lessons"`
}

func lessonsOf(t db.Task) (taskLessons, error) {
	var spec taskLessons
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return spec, fmt.Errorf("decode jobspec: %w", err)
	}
	return spec, nil
}

// checkLessons rejects lessons the leased JobSpec does not allow, before
// the completion transaction.
func (s *Service) checkLessons(t db.Task, ls []knowledge.Proposal) error {
	if len(ls) == 0 {
		return nil
	}
	ref := "task/" + audit.UUIDString(t.ID)
	spec, err := lessonsOf(t)
	if err != nil {
		return err
	}
	if spec.Lessons == nil {
		return resource.Reject(ref, resource.ReasonInvalid, "lessons", "the task's node does not allow lessons")
	}
	if s.opts.Lessons == nil {
		return resource.Reject(ref, resource.ReasonInvalid, "lessons", "this server does not record lessons")
	}
	if err := api.CheckLessons(ls, spec.Lessons.Max, spec.Lessons.AppliesTo); err != nil {
		return resource.Reject(ref, resource.ReasonInvalid, "lessons", "%v", err)
	}
	return nil
}

// proposeLessons records a succeeded task's lessons as pending.
func (s *Service) proposeLessons(ctx context.Context, q *db.Queries, t db.Task, run db.Run, ls []knowledge.Proposal, now time.Time) error {
	if len(ls) == 0 {
		return nil
	}
	spec, err := lessonsOf(t)
	if err != nil {
		return err
	}
	return s.opts.Lessons.Propose(ctx, q, knowledge.ProposingTask{Project: run.Project, Principal: run.TriggeredBy,
		RunID: run.ID, TaskID: t.ID, NodeKey: spec.NodeKey, Max: spec.Lessons.Max, AppliesTo: spec.Lessons.AppliesTo}, ls, now)
}
