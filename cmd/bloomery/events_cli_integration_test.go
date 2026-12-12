//go:build integration

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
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
		if _, err := webhooksig.Verify([]byte("s"), r.Header.Get(webhooksig.Header), body, time.Now()); err != nil {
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
	// The dispatcher turns outbox events into deliveries a batch at a time,
	// so "nothing pending" can be true before the last delivery exists:
	// wait for the newest one to have succeeded as well.
	var out string
	require.Eventually(t, func() bool {
		pending := mustCLI(t, "events", "deliveries", "--status", "pending")
		out = mustCLI(t, "events", "deliveries", "--page-size", "1")
		mu.Lock()
		defer mu.Unlock()
		return len(types) > 0 && !regexpPending.MatchString(pending) && strings.Contains(out, "succeeded")
	}, 10*time.Second, 50*time.Millisecond)
	require.Contains(t, out, "dev.bloomery.resource.applied")

	require.Contains(t, mustCLI(t, "events", "redeliver", "1"), "delivery 1 queued")
	first := regexp.MustCompile(`(?m)^1\s+hook\s+\S+\s+Organization acme\s+succeeded\s+2\b`)
	require.Eventually(t, func() bool {
		return first.MatchString(mustCLI(t, "events", "deliveries", "--before", "2"))
	}, 10*time.Second, 50*time.Millisecond, "the redelivered delivery succeeds on its second attempt")

	_, err := runCLI(t, "events", "deliveries", "--status", "weird")
	require.ErrorContains(t, err, "must be one of")
}

var regexpPending = regexp.MustCompile(`\bpending\b`)
