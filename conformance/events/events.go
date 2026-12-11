// Package events is the conformance suite for events.Sink (DESIGN §23.4).
package events

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
)

// Target is the far end of a sink under test.
type Target struct {
	// Received returns the events accepted so far, in order.
	Received func() []events.Event
	// Fail makes the next n attempts fail; permanent says whether retrying
	// could help.
	Fail func(n int, permanent bool)
}

// Run checks s against the sink contract.
func Run(t *testing.T, s events.Sink, target Target) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, s.Info().Name)
	e := events.Event{ID: "42", Source: "/bloomery/test", Type: "dev.bloomery.run.started", Subject: "run/r1",
		Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Data: json.RawMessage(`{"runId":"r1"}`)}

	require.NoError(t, s.Deliver(ctx, "d1", e))
	got := target.Received()
	require.Len(t, got, 1)
	require.Equal(t, e.ID, got[0].ID)
	require.Equal(t, e.Type, got[0].Type)
	require.Equal(t, e.Subject, got[0].Subject)
	require.True(t, e.Time.Equal(got[0].Time))
	require.JSONEq(t, string(e.Data), string(got[0].Data))

	target.Fail(1, false)
	err := s.Deliver(ctx, "d2", e)
	require.Error(t, err)
	require.False(t, errors.Is(err, events.ErrPermanent), "a transient failure is retried: %v", err)
	require.NoError(t, s.Deliver(ctx, "d2", e), "the retry succeeds")

	target.Fail(1, true)
	err = s.Deliver(ctx, "d3", e)
	require.ErrorIs(t, err, events.ErrPermanent)
	require.Len(t, target.Received(), 2)
}
