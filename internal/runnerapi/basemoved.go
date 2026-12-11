package runnerapi

import (
	"context"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// EventBranchMoved reports that the default branch moved past a run's base
// commit before integrating or opening an MR (DESIGN §18.1, §21).
const EventBranchMoved = "dev.bloomery.branch.moved"

// branchMoved emits branch.moved when a task (an integrate task or the
// open-MR action) found the default branch moved; it reports that in its
// `baseMoved` output, whether it then went on or failed.
func branchMoved(ctx context.Context, q *db.Queries, t db.Task, outputs map[string]any, now time.Time) error {
	moved, ok := outputs["baseMoved"].(map[string]any)
	if !ok {
		return nil
	}
	runID := audit.UUIDString(t.RunID)
	data := map[string]any{"runId": runID, "taskId": audit.UUIDString(t.ID), "kind": t.Kind, "status": t.Status}
	for _, k := range []string{"defaultBranch", "baseCommit", "head"} {
		data[k] = moved[k]
	}
	return outbox.Enqueue(ctx, q, outbox.Event{Type: EventBranchMoved, Subject: "run/" + runID, Data: data, Time: now})
}
