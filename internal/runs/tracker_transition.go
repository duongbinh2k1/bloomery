package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Ticket transitions (ADR 0064): audit actions and events.
const (
	AuditActionTrackerTransition        = "tracker.transition"
	AuditActionTrackerTransitionSkipped = "tracker.transition.skipped"
	EventTrackerTransitioned            = "dev.bloomery.tracker.transitioned"
	EventTrackerTransitionSkipped       = "dev.bloomery.tracker.transition_skipped"
)

// Stages of a ticket, in the order it moves through them; succeeded and
// failed are both last.
const (
	stageStarted   = "started"
	stageReview    = "review"
	stageSucceeded = "succeeded"
	stageFailed    = "failed"
)

func stageRank(stage string) int {
	switch stage {
	case stageStarted:
		return 1
	case stageReview:
		return 2
	case stageSucceeded, stageFailed:
		return 3
	default:
		return 0
	}
}

// runStage is the stage of a run with status and mrs merge requests.
func runStage(status engine.RunStatus, mrs int) string {
	switch {
	case status == engine.RunSucceeded:
		return stageSucceeded
	case status.Terminal():
		return stageFailed
	case mrs > 0:
		return stageReview
	default:
		return stageStarted
	}
}

// nextTransition returns the stage the ticket has reached and the status
// to move it to, empty when nothing moves: the stage is not past the one
// shown (a ticket never moves back) or names no status.
func nextTransition(tr api.TrackerTransitions, shown string, status engine.RunStatus, mrs int) (stage, target string) {
	stage = runStage(status, mrs)
	if stageRank(stage) <= stageRank(shown) {
		return shown, ""
	}
	switch stage {
	case stageStarted:
		return stage, tr.Started
	case stageReview:
		return stage, tr.Review
	case stageSucceeded:
		return stage, tr.Succeeded
	default:
		return stage, tr.Failed
	}
}

// transitionsJSON is what tracker_issues stores: the project's
// transitions when the run starts.
func transitionsJSON(pt *api.ProjectTracker) ([]byte, error) {
	tr := api.TrackerTransitions{}
	if pt != nil && pt.Transitions != nil {
		tr = *pt.Transitions
	}
	raw, err := json.Marshal(tr)
	if err != nil {
		return nil, fmt.Errorf("encode tracker transitions: %w", err)
	}
	return raw, nil
}

// transitionResult is a transition the sync attempted.
type transitionResult struct {
	stage, status string
	// skipped is why the ticket did not move (tracker.ErrNoTransition).
	skipped error
}

// transition moves the ticket to target. A ticket that cannot move there
// is skipped, not retried: the workflow will not change on its own.
func transition(ctx context.Context, p tracker.Provider, ref tracker.IssueRef, stage, target string) (*transitionResult, error) {
	if target == "" {
		return nil, nil
	}
	res := &transitionResult{stage: stage, status: target}
	err := p.Transition(ctx, ref, target)
	if errors.Is(err, tracker.ErrNoTransition) {
		res.skipped = err
		return res, nil
	}
	if err != nil {
		return nil, err
	}
	return res, nil
}

// recordTransition audits the transition with its event.
func recordTransition(ctx context.Context, q *db.Queries, run db.Run, ti db.TrackerIssue, res *transitionResult, now time.Time) error {
	data := map[string]any{"runId": audit.UUIDString(run.ID), "provider": ti.Provider, "issue": ti.IssueKey,
		"stage": res.stage, "status": res.status}
	if res.skipped != nil {
		data["reason"] = trackerErrorText(res.skipped)
		return record(ctx, q, run, "server", AuditActionTrackerTransitionSkipped, EventTrackerTransitionSkipped, data, now)
	}
	return record(ctx, q, run, "server", AuditActionTrackerTransition, EventTrackerTransitioned, data, now)
}
