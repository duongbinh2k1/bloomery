package eventswebhook

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
)

func TestDeliver(t *testing.T) {
	t.Setenv("WH_TEST_SECRET", "secret")
	status := http.StatusOK
	var got struct {
		header http.Header
		body   []byte
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.header, got.body = r.Header.Clone(), must(io.ReadAll(r.Body))
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	s, err := events.Builtins.New(t.Context(), Name, plugin.Config{"url": srv.URL, "secretEnv": "WH_TEST_SECRET", "timeout": "2s"}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, Name, s.Info().Name)

	ev := events.Event{ID: "42", Source: "/bloomery", Type: "dev.bloomery.budget.exceeded", Subject: "run/r/node/implement",
		Time: time.Unix(1_700_000_000, 0).UTC(), Data: json.RawMessage(`{"node":"implement"}`)}
	require.NoError(t, s.Deliver(t.Context(), "d-1", ev))
	require.Equal(t, "application/cloudevents+json", got.header.Get("Content-Type"))
	require.Equal(t, "d-1", got.header.Get(HeaderDelivery))
	require.Equal(t, ev.Type, got.header.Get(HeaderEvent))
	_, err = webhooksig.Verify([]byte("secret"), got.header.Get(HeaderSignature), got.body, time.Now())
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(got.body, &wire))
	require.Equal(t, "1.0", wire["specversion"])
	require.Equal(t, "42", wire["id"])

	for code, permanent := range map[int]bool{
		http.StatusInternalServerError: false, http.StatusBadGateway: false, http.StatusTooManyRequests: false,
		http.StatusRequestTimeout: false, http.StatusBadRequest: true, http.StatusGone: true, http.StatusFound: true,
	} {
		status = code
		err := s.Deliver(t.Context(), "d-2", ev)
		require.Error(t, err, code)
		require.Equal(t, permanent, errorsIs(err), "HTTP %d permanent", code)
	}

	srv.Close()
	err = s.Deliver(t.Context(), "d-3", ev)
	require.Error(t, err)
	require.False(t, errorsIs(err), "a connection error is retried")
}

func errorsIs(err error) bool { return errors.Is(err, events.ErrPermanent) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
