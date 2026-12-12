package events

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/events"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	eventswebhook "github.com/duongbinh2k1/bloomery/plugins/events-webhook"
)

func TestBuiltinSinks(t *testing.T) {
	for _, name := range events.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			switch name {
			case eventswebhook.Name:
				cfg, target := webhookTarget(t)
				s, err := events.Builtins.New(t.Context(), name, cfg, plugin.Host{})
				require.NoError(t, err)
				Run(t, s, target)
			default:
				t.Fatalf("add a conformance target for builtin sink %q", name)
			}
		})
	}
}

// webhookTarget is an HTTP receiver that checks signatures.
func webhookTarget(t *testing.T) (plugin.Config, Target) {
	const secret = "s3cret"
	t.Setenv("CONFORMANCE_WEBHOOK_SECRET", secret)
	var mu sync.Mutex
	var got []events.Event
	fail, permanent := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if _, err := webhooksig.Verify([]byte(secret), r.Header.Get(webhooksig.Header), body, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if fail > 0 {
			fail--
			if permanent {
				http.Error(w, "nope", http.StatusBadRequest)
			} else {
				http.Error(w, "busy", http.StatusServiceUnavailable)
			}
			return
		}
		var e events.Event
		if err := json.Unmarshal(body, &e); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		got = append(got, e)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return plugin.Config{"url": srv.URL, "secretEnv": "CONFORMANCE_WEBHOOK_SECRET"}, Target{
		Received: func() []events.Event { mu.Lock(); defer mu.Unlock(); return append([]events.Event(nil), got...) },
		Fail:     func(n int, p bool) { mu.Lock(); defer mu.Unlock(); fail, permanent = n, p },
	}
}
