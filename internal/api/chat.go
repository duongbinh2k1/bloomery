package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// ChatPrefix is where chat callbacks arrive: POST /chat/<provider>
// (ADR 0037).
const ChatPrefix = "/chat/"

// NewChatHandler serves chat callbacks: button clicks, dialog submissions
// and commands. The provider plugin authenticates each request (Slack
// signs it); callers carry no Bloomery token.
func NewChatHandler(svc *runs.Service, chatFor runs.ChatResolver, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ChatPrefix+"{provider}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("provider")
		lg := log.With("provider", name)
		p, err := chatFor(name)
		if err != nil {
			http.Error(w, "unknown provider", http.StatusNotFound)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxHookBody)
		in, err := p.ReadInbound(r.Context(), r)
		switch {
		case errors.Is(err, chat.ErrHandled), errors.Is(err, chat.ErrIgnored):
			w.WriteHeader(http.StatusOK)
			return
		case errors.Is(err, chat.ErrUnauthenticated):
			lg.WarnContext(r.Context(), "chat callback rejected", "error", err)
			http.Error(w, "verification failed", http.StatusUnauthorized)
			return
		case err != nil:
			lg.WarnContext(r.Context(), "chat callback", "error", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		p.WriteReply(r.Context(), w, in, svc.HandleChat(r.Context(), name, in))
	})
	return mux
}
