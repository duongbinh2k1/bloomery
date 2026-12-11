package telemetry

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDerivedIDsTieServerAndRunnerSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := NewProvider("test", sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	const run, node, task = "6f1c2a9e-7b1d-4c55-9f00-0a1b2c3d4e5f", "node-1", "task-1"
	tr := TraceID(run)
	require.Equal(t, "6f1c2a9e7b1d4c559f000a1b2c3d4e5f", tr.String(), "the trace id is the run id")
	require.NotEqual(t, SpanID(KindNode, "x"), SpanID(KindTask, "x"), "kinds do not collide")

	// The runner starts its spans from the JobSpec's traceparent first.
	ctx := FromTraceparent(context.Background(), Traceparent(run, task))
	_, sb := Tracer().Start(ctx, "sandbox.create")
	sb.End()

	t0 := time.Now().Add(-time.Minute)
	Record(context.Background(), Span{Name: "task", Trace: tr, ID: SpanID(KindTask, task), Parent: SpanID(KindNode, node),
		Start: t0, End: t0.Add(time.Second), Attrs: []attribute.KeyValue{attribute.String("bloomery.task_id", task)}})
	Record(context.Background(), Span{Name: "node", Trace: tr, ID: SpanID(KindNode, node), Parent: SpanID(KindRun, run),
		Start: t0, End: t0.Add(2 * time.Second), Err: "failed"})
	Record(context.Background(), Span{Name: "run", Trace: tr, ID: SpanID(KindRun, run), Start: t0, End: t0.Add(3 * time.Second)})

	spans := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		spans[s.Name()] = s
		require.Equal(t, tr, s.SpanContext().TraceID(), s.Name())
	}
	require.Len(t, spans, 4)
	require.Equal(t, SpanID(KindTask, task), spans["sandbox.create"].Parent().SpanID())
	require.Equal(t, SpanID(KindTask, task), spans["task"].SpanContext().SpanID())
	require.Equal(t, SpanID(KindNode, node), spans["task"].Parent().SpanID())
	require.Equal(t, SpanID(KindRun, run), spans["node"].Parent().SpanID())
	require.False(t, spans["run"].Parent().IsValid(), "the run span is the root")
	require.Equal(t, SpanID(KindRun, run), spans["run"].SpanContext().SpanID())
	require.Equal(t, "failed", spans["node"].Status().Description)
	require.True(t, spans["task"].StartTime().Equal(t0))

	_, other := Tracer().Start(context.Background(), "unrelated")
	other.End()
	require.NotEqual(t, tr, other.SpanContext().TraceID(), "spans without derived ids get random ones")
	require.True(t, TraceID("not-a-uuid").IsValid(), "a non-UUID run id still gets a trace id")
}

func TestSetupWithoutEndpointIsNoop(t *testing.T) {
	shutdown, err := Setup(t.Context(), Config{}, "x")
	require.NoError(t, err)
	require.NoError(t, shutdown(t.Context()))
}
