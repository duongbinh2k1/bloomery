//go:build integration

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
	eventswebhook "github.com/duongbinh2k1/bloomery/plugins/events-webhook"
)

// Events applied through the API reach a configured webhook, signed; an
// operator lists deliveries and redelivers one.
func TestEventsCLI(t *testing.T) {
	t.Setenv("CLI_WEBHOOK_SECRET", "s")
	var mu sync.Mutex
	var types []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if eventswebhook.Verify([]byte("s"), r.Header.Get(eventswebhook.HeaderSignature), body, time.Now()) != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		types = append(types, r.Header.Get(eventswebhook.HeaderEvent))
		mu.Unlock()
	}))
	t.Cleanup(hook.Close)
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.EventSinks = []server.EventSinkConfig{{Name: "hook", Plugin: "webhook",
			Config: map[string]any{"url": hook.URL, "secretEnv": "CLI_WEBHOOK_SECRET"}, Types: []string{"dev.bloomery.resource.*"}}}
		sc.Events = server.EventsConfig{PollInterval: 20 * time.Millisecond}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", "../../examples/")
	require.Eventually(t, func() bool {
		out := mustCLI(t, "events", "deliveries", "--status", "pending")
		mu.Lock()
		defer mu.Unlock()
		return len(types) > 0 && !regexpPending.MatchString(out)
	}, 10*time.Second, 50*time.Millisecond)
	out := mustCLI(t, "events", "deliveries", "--page-size", "1")
	require.Contains(t, out, "dev.bloomery.resource.applied")
	require.Contains(t, out, "succeeded")

	require.Contains(t, mustCLI(t, "events", "redeliver", "1"), "delivery 1 queued")
	first := regexp.MustCompile(`(?m)^1\s+hook\s+\S+\s+Organization acme\s+succeeded\s+2\b`)
	require.Eventually(t, func() bool {
		return first.MatchString(mustCLI(t, "events", "deliveries", "--before", "2"))
	}, 10*time.Second, 50*time.Millisecond, "the redelivered delivery succeeds on its second attempt")

	_, err := runCLI(t, "events", "deliveries", "--status", "weird")
	require.ErrorContains(t, err, "must be one of")
}

var regexpPending = regexp.MustCompile(`\bpending\b`)
