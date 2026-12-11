// Package telemetry sets up OpenTelemetry tracing for the server and the
// runner and derives the ids that tie their spans into one trace per run
// (DESIGN §22.1).
//
// A run's trace id is its UUID. The run, node and task spans have span ids
// derived from their ids, so the server can emit each one when the thing
// finishes (the engine is a reconciler; nothing stays open for the length
// of a run) and the runner can parent its spans to the task span before
// the server has emitted it: the JobSpec carries the task's traceparent.
package telemetry

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

// Scope is the instrumentation scope of Bloomery's spans.
const Scope = "github.com/duongbinh2k1/bloomery"

// Config configures tracing; an empty endpoint disables export.
type Config struct {
	// OTLPEndpoint is an OTLP/HTTP collector URL, e.g. http://otel:4318.
	OTLPEndpoint string `yaml:"otlpEndpoint" json:"otlpEndpoint"`
}

// NewProvider returns a tracer provider that honours the ids this package
// derives. Pass span processors or exporters as options.
func NewProvider(service string, opts ...sdktrace.TracerProviderOption) *sdktrace.TracerProvider {
	res := resource.NewSchemaless(semconv.ServiceName(service))
	all := append([]sdktrace.TracerProviderOption{sdktrace.WithIDGenerator(ids{}), sdktrace.WithResource(res)}, opts...)
	return sdktrace.NewTracerProvider(all...)
}

// Setup installs a global tracer provider exporting to cfg.OTLPEndpoint.
// With no endpoint it changes nothing (spans go nowhere) and the returned
// shutdown is a no-op.
func Setup(ctx context.Context, cfg Config, service string) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if cfg.OTLPEndpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(strings.TrimRight(cfg.OTLPEndpoint, "/")+"/v1/traces"))
	if err != nil {
		return nil, fmt.Errorf("otlp exporter: %w", err)
	}
	tp := NewProvider(service, sdktrace.WithBatcher(exp))
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Tracer is Bloomery's tracer from the global provider.
func Tracer() trace.Tracer { return otel.Tracer(Scope) }

// TraceID is the trace of run runID (a UUID, dashes optional).
func TraceID(runID string) trace.TraceID {
	var t trace.TraceID
	if b, err := hex.DecodeString(strings.ReplaceAll(runID, "-", "")); err == nil && len(b) == len(t) {
		copy(t[:], b)
		return t
	}
	sum := sha256.Sum256([]byte("run:" + runID))
	copy(t[:], sum[:])
	return t
}

// Span kinds for SpanID.
const (
	KindRun  = "run"
	KindNode = "node"
	KindTask = "task"
)

// SpanID is the span of a run, node instance or task, by kind and id.
func SpanID(kind, id string) trace.SpanID {
	var s trace.SpanID
	sum := sha256.Sum256([]byte(kind + ":" + id))
	copy(s[:], sum[:])
	return s
}

// Traceparent is the W3C traceparent naming the task span of taskID in
// run runID; it goes into the JobSpec.
func Traceparent(runID, taskID string) string {
	return fmt.Sprintf("00-%s-%s-01", TraceID(runID), SpanID(KindTask, taskID))
}

// FromTraceparent returns ctx with the remote parent a traceparent names;
// a malformed value leaves ctx alone.
func FromTraceparent(ctx context.Context, tp string) context.Context {
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": tp})
}

// Span is a finished span to record with derived ids.
type Span struct {
	Name       string
	Trace      trace.TraceID
	ID         trace.SpanID
	Parent     trace.SpanID // zero for a root span
	Start, End time.Time
	Attrs      []attribute.KeyValue
	// Err marks the span failed with this description.
	Err string
}

// Record emits s through the global provider. It needs a provider from
// NewProvider to keep the ids; others assign their own.
func Record(ctx context.Context, s Span) {
	ctx = context.WithValue(ctx, wantKey{}, s)
	opts := []trace.SpanStartOption{trace.WithTimestamp(s.Start), trace.WithAttributes(s.Attrs...)}
	if s.Parent.IsValid() {
		ctx = trace.ContextWithRemoteSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: s.Trace, SpanID: s.Parent, TraceFlags: trace.FlagsSampled, Remote: true}))
	} else {
		opts = append(opts, trace.WithNewRoot())
	}
	_, span := Tracer().Start(ctx, s.Name, opts...)
	if s.Err != "" {
		span.SetStatus(codes.Error, s.Err)
	}
	span.End(trace.WithTimestamp(s.End))
}

type wantKey struct{}

// ids is an IDGenerator that uses the ids a Record call asks for and
// random ids otherwise.
type ids struct{}

func (ids) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	if s, ok := ctx.Value(wantKey{}).(Span); ok && s.Trace.IsValid() && s.ID.IsValid() {
		return s.Trace, s.ID
	}
	var t trace.TraceID
	var sp trace.SpanID
	_, _ = rand.Read(t[:])
	_, _ = rand.Read(sp[:])
	return t, sp
}

func (ids) NewSpanID(ctx context.Context, _ trace.TraceID) trace.SpanID {
	if s, ok := ctx.Value(wantKey{}).(Span); ok && s.ID.IsValid() {
		return s.ID
	}
	var sp trace.SpanID
	_, _ = rand.Read(sp[:])
	return sp
}
