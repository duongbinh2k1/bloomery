//go:build integration

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// DESIGN §22.1: one trace per run. The server's run, node and task spans
// and the runner's spans (in one process here, as in `bloomery dev`) share
// the run's trace id and nest run → node → task → runner.task → phases.
func TestDemoTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(telemetry.NewProvider("test", sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	var out bytes.Buffer
	res, err := runDemo(t.Context(), t.TempDir(), demoOptions{}, &out, slog.New(slog.DiscardHandler))
	require.NoError(t, err, out.String())
	require.Equal(t, "succeeded", res.Status)

	tr := telemetry.TraceID(res.RunID)
	byID := map[string]sdktrace.ReadOnlySpan{}
	var names []string
	for _, s := range rec.Ended() {
		if s.SpanContext().TraceID() != tr {
			continue
		}
		byID[s.SpanContext().SpanID().String()] = s
		names = append(names, s.Name())
	}
	root, ok := byID[telemetry.SpanID(telemetry.KindRun, res.RunID).String()]
	require.True(t, ok, "run span; got %v", names)
	require.False(t, root.Parent().IsValid())

	chain := func(s sdktrace.ReadOnlySpan) []string {
		var c []string
		for s != nil {
			c = append(c, strings.Fields(s.Name())[0])
			p, ok := byID[s.Parent().SpanID().String()]
			if !s.Parent().IsValid() || !ok {
				break
			}
			s = p
		}
		return c
	}
	found := map[string][]string{}
	for _, s := range byID {
		found[s.Name()] = chain(s)
	}
	require.Equal(t, []string{"sandbox.create", "runner.task", "task", "node", "run"}, found["sandbox.create"], "%v", names)
	require.Equal(t, []string{"harness.run", "runner.task", "task", "node", "run"}, found["harness.run"])
	require.Equal(t, []string{"verify.check", "runner.task", "task", "node", "run"}, found["verify.check"])
	require.Equal(t, []string{"node", "run"}, found["node implement"])
	require.Contains(t, found, "task agent")
}
