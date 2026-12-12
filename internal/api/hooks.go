package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
)

// HooksPrefix is where inbound webhooks arrive: POST /hooks/<provider>/<project>.
const HooksPrefix = "/hooks/"

// MaxHookBody bounds an inbound webhook body.
const MaxHookBody = 1 << 20

// NewHooksHandler serves inbound webhooks (DESIGN §21) from SCM providers,
// from issue trackers (ADR 0039) and from CI outside the SCM at
// /hooks/ci/<project> (ADR 0057); a provider name belongs to one of them.
// The provider plugin, or for CI the project's signing secret,
// authenticates the request; the webhook id is the project name. Callers
// carry no Bloomery token. trackerFor may be nil.
func NewHooksHandler(svc *runs.Service, scmFor runs.SCMResolver, trackerFor runs.TrackerResolver, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+HooksPrefix+"{provider}/{id}", func(w http.ResponseWriter, r *http.Request) {
		provider, project := r.PathValue("provider"), r.PathValue("id")
		lg := log.With("provider", provider, "project", project)
		r.Body = http.MaxBytesReader(w, r.Body, MaxHookBody)
		if provider == runs.CIHookProvider {
			serveCIHook(w, r, svc, project, lg)
			return
		}
		if p, err := scmFor(provider); err == nil {
			serveSCMHook(w, r, svc, p, provider, project, lg)
			return
		}
		if trackerFor != nil {
			if p, err := trackerFor(provider); err == nil {
				serveTrackerHook(w, r, svc, p, provider, project, lg)
				return
			}
		}
		http.Error(w, "unknown provider", http.StatusNotFound)
	})
	return mux
}

func serveSCMHook(w http.ResponseWriter, r *http.Request, svc *runs.Service, p scm.Provider, provider, project string, lg *slog.Logger) {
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
	if !deliveryFailed(w, r, err, lg) {
		lg.InfoContext(r.Context(), "inbound webhook", "signal", ev.Signal, "signals", len(res.Signals), "started", len(res.Runs))
		body := map[string]any{"signal": ev.Signal, "signals": orEmpty(res.Signals)}
		if ev.Issue != nil {
			body = map[string]any{"runs": orEmpty(res.Runs)}
		}
		writeAccepted(w, body)
	}
}

func serveCIHook(w http.ResponseWriter, r *http.Request, svc *runs.Service, project string, lg *slog.Logger) {
	body, err := io.ReadAll(r.Body)
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "could not read the request body", http.StatusBadRequest)
		return
	}
	res, err := svc.DeliverCI(r.Context(), project, r.Header.Get(webhooksig.Header), body)
	if errors.Is(err, runs.ErrHookUnauthenticated) {
		lg.WarnContext(r.Context(), "inbound webhook rejected", "error", err)
		http.Error(w, "webhook verification failed", http.StatusUnauthorized)
		return
	}
	if !deliveryFailed(w, r, err, lg) {
		lg.InfoContext(r.Context(), "inbound webhook", "signals", len(res.Signals))
		writeAccepted(w, map[string]any{"signals": orEmpty(res.Signals)})
	}
}

func serveTrackerHook(w http.ResponseWriter, r *http.Request, svc *runs.Service, p tracker.Provider, provider, project string, lg *slog.Logger) {
	ev, err := p.ReadInbound(r.Context(), r)
	switch {
	case errors.Is(err, tracker.ErrIgnoredEvent):
		w.WriteHeader(http.StatusAccepted)
		return
	case errors.Is(err, tracker.ErrUnauthenticated):
		lg.WarnContext(r.Context(), "inbound webhook rejected", "error", err)
		http.Error(w, "webhook verification failed", http.StatusUnauthorized)
		return
	case err != nil: // verified, but the tracker could not be read: let it retry
		lg.ErrorContext(r.Context(), "inbound webhook", "error", err)
		http.Error(w, "could not read the issue", http.StatusBadGateway)
		return
	}
	res, err := svc.DeliverTracker(r.Context(), provider, project, ev)
	if !deliveryFailed(w, r, err, lg) {
		lg.InfoContext(r.Context(), "inbound webhook", "issue", ev.Issue.Key, "started", len(res.Runs))
		writeAccepted(w, map[string]any{"runs": orEmpty(res.Runs)})
	}
}

// deliveryFailed writes the response for a delivery error and reports
// whether there was one.
func deliveryFailed(w http.ResponseWriter, r *http.Request, err error, lg *slog.Logger) bool {
	var ae *resource.AdmissionError
	switch {
	case err == nil:
		return false
	case errors.Is(err, runs.ErrDuplicateDelivery):
		lg.WarnContext(r.Context(), "inbound webhook replayed")
		writeAccepted(w, map[string]any{"duplicate": true}) // the provider must not retry
	case errors.Is(err, runs.ErrUnknownHook):
		http.Error(w, "unknown webhook", http.StatusNotFound)
	case errors.As(err, &ae):
		http.Error(w, ae.Error(), http.StatusBadRequest)
	default:
		lg.ErrorContext(r.Context(), "inbound webhook", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return true
}

func writeAccepted(w http.ResponseWriter, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(body)
}

func orEmpty(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}
