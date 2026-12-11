package engine

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// emitSpans records the spans of nodes and the run that a committed
// decision finished (DESIGN §22.1). Task spans come from CompleteTask.
func emitSpans(ctx context.Context, a applied) {
	runID := a.st.Run.ID
	if runID == "" {
		return
	}
	trace := telemetry.TraceID(runID)
	runSpan := telemetry.SpanID(telemetry.KindRun, runID)
	for _, t := range a.d.Transitions {
		if !t.Finish {
			continue
		}
		n, ok := nodeByID(a.st, t.NodeID)
		if !ok {
			continue
		}
		start := n.ReadyAt
		if n.StartedAt != nil {
			start = *n.StartedAt
		}
		s := telemetry.Span{Name: "node " + n.Key, Trace: trace, ID: telemetry.SpanID(telemetry.KindNode, n.ID), Parent: runSpan,
			Start: start, End: a.now, Attrs: []attribute.KeyValue{
				attribute.String("bloomery.run_id", runID), attribute.String("bloomery.node_key", n.Key),
				attribute.Int("bloomery.visit", n.Visit), attribute.String("bloomery.node_type", n.Type),
				attribute.String("bloomery.status", string(t.To)), attribute.Float64("bloomery.cost_usd", n.CostUSD)}}
		if t.Error != nil && t.To != NodeSucceeded && t.To != NodeSkipped {
			s.Err = t.Error.Code + ": " + t.Error.Message
		}
		telemetry.Record(ctx, s)
	}
	if rt := a.d.RunTransition; rt != nil && rt.To.Terminal() {
		s := telemetry.Span{Name: "run " + a.row.Workflow, Trace: trace, ID: runSpan,
			Start: a.row.CreatedAt.Time, End: a.now, Attrs: []attribute.KeyValue{
				attribute.String("bloomery.run_id", runID), attribute.String("bloomery.project", a.row.Project),
				attribute.String("bloomery.workflow", a.row.Workflow), attribute.String("bloomery.status", string(rt.To)),
				attribute.Float64("bloomery.cost_usd", a.st.Run.CostUSD)}}
		if rt.Error != nil {
			s.Err = rt.Error.Code + ": " + rt.Error.Message
		}
		telemetry.Record(ctx, s)
	}
}

func nodeByID(st RunState, id string) (Node, bool) {
	for _, n := range st.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}
