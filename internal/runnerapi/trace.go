package runnerapi

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// taskSpan records the task span the runner's spans hang under (DESIGN
// §22.1), from the runner's reported start and finish.
func taskSpan(ctx context.Context, t db.Task, r *Runner, status string, res Result) {
	runID, taskID := audit.UUIDString(t.RunID), audit.UUIDString(t.ID)
	by := "server" // server-run actions have no runner
	if r != nil {
		by = r.Name
	}
	start, end := res.StartedAt, res.FinishedAt
	if start.IsZero() {
		start = t.CreatedAt.Time
	}
	if end.Before(start) {
		end = start
	}
	s := telemetry.Span{Name: "task " + t.Kind, Trace: telemetry.TraceID(runID), ID: telemetry.SpanID(telemetry.KindTask, taskID),
		Parent: telemetry.SpanID(telemetry.KindNode, audit.UUIDString(t.NodeID)), Start: start, End: end,
		Attrs: []attribute.KeyValue{attribute.String("bloomery.run_id", runID), attribute.String("bloomery.task_id", taskID),
			attribute.String("bloomery.kind", t.Kind), attribute.Int("bloomery.attempt", int(t.Attempt)),
			attribute.String("bloomery.runner", by), attribute.String("bloomery.status", status),
			attribute.Float64("bloomery.cost_usd", res.Usage.CostUSD)}}
	if !res.Succeeded {
		s.Err = res.ErrorCode + ": " + res.ErrorMessage
	}
	telemetry.Record(ctx, s)
}
