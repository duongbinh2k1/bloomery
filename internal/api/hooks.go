package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// HooksPrefix is where inbound webhooks arrive: POST /hooks/<provider>/<project>.
const HooksPrefix = "/hooks/"

// MaxHookBody bounds an inbound webhook body.
const MaxHookBody = 1 << 20

// NewHooksHandler serves inbound SCM webhooks (DESIGN §21). The provider
// plugin authenticates the request (shared secret or signature); the
// webhook id is the project name. Callers carry no Bloomery token.
func NewHooksHandler(svc *runs.Service, scmFor runs.SCMResolver, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+HooksPrefix+"{provider}/{id}", func(w http.ResponseWriter, r *http.Request) {
		provider, project := r.PathValue("provider"), r.PathValue("id")
		lg := log.With("provider", provider, "project", project)
		p, err := scmFor(provider)
		if err != nil {
			http.Error(w, "unknown provider", http.StatusNotFound)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxHookBody)
		ev, err := p.VerifyInboundWebhook(r)
		switch {
		case errors.Is(err, scm.ErrNotSupported):
			http.Error(w, "this provider sends no webhooks", http.StatusNotFound)
			return
		case errors.Is(err, scm.ErrIgnoredEvent):
			w.WriteHeader(http.StatusAccepted) // verified, but nothing to signal
			return
		case err != nil:
			lg.WarnContext(r.Context(), "inbound webhook rejected", "error", err)
			http.Error(w, "webhook verification failed", http.StatusUnauthorized)
			return
		}
		res, err := svc.DeliverInbound(r.Context(), provider, project, ev)
		var ae *resource.AdmissionError
		switch {
		case errors.Is(err, runs.ErrDuplicateDelivery):
			lg.WarnContext(r.Context(), "inbound webhook replayed", "signal", ev.Signal)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted) // the provider must not retry
			_, _ = w.Write([]byte(`{"duplicate":true}`))
			return
		case errors.Is(err, runs.ErrUnknownHook):
			http.Error(w, "unknown webhook", http.StatusNotFound)
			return
		case errors.As(err, &ae):
			http.Error(w, ae.Error(), http.StatusBadRequest)
			return
		case err != nil:
			lg.ErrorContext(r.Context(), "inbound webhook", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		lg.InfoContext(r.Context(), "inbound webhook", "signal", ev.Signal, "signals", len(res.Signals), "started", len(res.Runs))
		ids := res.Signals
		if ids == nil {
			ids = []string{}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		body := map[string]any{"signal": ev.Signal, "signals": ids}
		if ev.Issue != nil {
			started := res.Runs
			if started == nil {
				started = []string{}
			}
			body = map[string]any{"runs": started}
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	return mux
}
