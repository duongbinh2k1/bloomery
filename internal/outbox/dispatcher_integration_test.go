//go:build integration

package outbox

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
	eventswebhook "github.com/duongbinh2k1/bloomery/plugins/events-webhook"
)

// receiver is a webhook endpoint that checks signatures, fails on demand
// and records when each attempt arrived.
type receiver struct {
	*httptest.Server
	mu       sync.Mutex
	fail     int
	status   int
	attempts []time.Time
	got      []events.Event
	headers  []http.Header
}

func newReceiver(t *testing.T, secret string) *receiver {
	r := &receiver{status: http.StatusServiceUnavailable}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.attempts = append(r.attempts, time.Now())
		if _, err := webhooksig.Verify([]byte(secret), req.Header.Get(webhooksig.Header), body, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		if r.fail > 0 {
			r.fail--
			w.WriteHeader(r.status)
			return
		}
		var e events.Event
		if err := json.Unmarshal(body, &e); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.got = append(r.got, e)
		r.headers = append(r.headers, req.Header.Clone())
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) snapshot() ([]time.Time, []events.Event, []http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Time(nil), r.attempts...), append([]events.Event(nil), r.got...), append([]http.Header(nil), r.headers...)
}

func setupStore(t *testing.T) *store.Store {
	t.Helper()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(t.Context(), url)
	require.NoError(t, err)
	st, err := store.Open(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	return st
}

func webhookSink(t *testing.T, name, url string, types ...string) Sink {
	t.Helper()
	t.Setenv("TEST_WEBHOOK_SECRET", "whsec")
	s, err := eventswebhook.New(t.Context(), eventswebhook.Config{URL: url, SecretEnv: "TEST_WEBHOOK_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	return Sink{Name: name, Sink: s, Types: types}
}

func enqueue(t *testing.T, st *store.Store, typ string, data map[string]any) {
	t.Helper()
	require.NoError(t, st.InTx(t.Context(), func(q *db.Queries) error {
		return Enqueue(t.Context(), q, Event{Type: typ, Subject: "run/r1", Data: data, Time: time.Now()})
	}))
}

// M6 DoD: the webhook receives signed CloudEvents, and an endpoint failing
// three times is retried with exponential backoff.
func TestWebhookRetriesWithBackoff(t *testing.T) {
	st := setupStore(t)
	rcv := newReceiver(t, "whsec")
	rcv.fail = 3
	const base = 200 * time.Millisecond
	d, err := NewDispatcher(st, []Sink{webhookSink(t, "hooks", rcv.URL, "dev.bloomery.budget.*")},
		Options{PollInterval: 20 * time.Millisecond, Retry: Retry{Base: base, Max: time.Minute, Jitter: -1}})
	require.NoError(t, err)
	enqueue(t, st, "dev.bloomery.run.started", map[string]any{"runId": "r1"}) // filtered out
	enqueue(t, st, "dev.bloomery.budget.exceeded", map[string]any{"runId": "r1", "node": "impl"})
	go d.Run(t.Context())

	require.Eventually(t, func() bool { _, got, _ := rcv.snapshot(); return len(got) == 1 }, 10*time.Second, 10*time.Millisecond)
	attempts, got, headers := rcv.snapshot()
	require.Len(t, attempts, 4, "three failures, then success")
	for i := 1; i < len(attempts); i++ {
		want := base << (i - 1) // 200ms, 400ms, 800ms
		gap := attempts[i].Sub(attempts[i-1])
		require.GreaterOrEqual(t, gap, want, "attempt %d came too early", i+1)
		require.Less(t, gap, want+300*time.Millisecond, "attempt %d came too late", i+1)
	}
	e := got[0]
	require.Equal(t, "dev.bloomery.budget.exceeded", e.Type)
	require.Equal(t, DefaultSource, e.Source)
	require.Equal(t, "run/r1", e.Subject)
	require.JSONEq(t, `{"runId":"r1","node":"impl"}`, string(e.Data))
	require.Equal(t, "application/cloudevents+json", headers[0].Get("Content-Type"))
	require.Equal(t, "dev.bloomery.budget.exceeded", headers[0].Get(eventswebhook.HeaderEvent))

	// The receiver answers before the dispatcher records the result.
	var rows []db.ListDeliveriesRow
	require.Eventually(t, func() bool {
		rows, err = st.Queries().ListDeliveries(t.Context(), db.ListDeliveriesParams{Max: 10})
		return err == nil && len(rows) == 1 && rows[0].Status == "succeeded"
	}, 5*time.Second, 10*time.Millisecond)
	require.EqualValues(t, 4, rows[0].Attempts)
	require.Equal(t, headers[0].Get(eventswebhook.HeaderDelivery), json.Number(itoa(rows[0].ID)).String())
}

// Deliveries stop on a permanent failure or once the retry window is over;
// a failed delivery can be queued again.
func TestWebhookGivesUpAndRedelivers(t *testing.T) {
	st := setupStore(t)
	rcv := newReceiver(t, "whsec")
	rcv.fail, rcv.status = 1, http.StatusBadRequest
	slow := newReceiver(t, "whsec")
	slow.fail = 1000
	d, err := NewDispatcher(st, []Sink{webhookSink(t, "bad", rcv.URL), webhookSink(t, "down", slow.URL)},
		Options{PollInterval: 20 * time.Millisecond, Retry: Retry{Base: 50 * time.Millisecond, Max: time.Second, For: 300 * time.Millisecond, Jitter: -1}})
	require.NoError(t, err)
	enqueue(t, st, "dev.bloomery.run.completed", map[string]any{"runId": "r1"})
	go d.Run(t.Context())

	failed := func() []db.ListDeliveriesRow {
		rows, err := st.Queries().ListDeliveries(t.Context(), db.ListDeliveriesParams{Status: "failed", Max: 10})
		require.NoError(t, err)
		return rows
	}
	require.Eventually(t, func() bool { return len(failed()) == 2 }, 10*time.Second, 20*time.Millisecond)
	for _, r := range failed() {
		switch r.Sink {
		case "bad":
			require.EqualValues(t, 1, r.Attempts, "a 400 is not retried")
			require.Contains(t, r.LastError.String, "HTTP 400")
		case "down":
			require.Greater(t, r.Attempts, int32(2), "retried until the window closed")
			require.LessOrEqual(t, r.LastAttemptAt.Time.Sub(r.CreatedAt.Time), 300*time.Millisecond)
		}
	}

	bad := failed()[0]
	if bad.Sink != "bad" {
		bad = failed()[1]
	}
	_, err = st.Queries().Redeliver(t.Context(), db.RedeliverParams{Now: ts(time.Now()), ID: bad.ID})
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, got, _ := rcv.snapshot(); return len(got) == 1 }, 5*time.Second, 20*time.Millisecond)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
