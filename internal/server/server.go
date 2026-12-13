// Package server bootstraps the control-plane server: HTTP mux, middleware, lifecycle.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/api"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/checkrules"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
	"github.com/duongbinh2k1/bloomery/internal/outbox/deliveries"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runnerapi"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/internal/scim"
	"github.com/duongbinh2k1/bloomery/internal/skills"
)

const (
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 15 * time.Second
)

// Deps are the server's collaborators.
type Deps struct {
	DB      api.Pinger
	Version string
	Log     *slog.Logger
	// Resources serves ResourceService and AdminService; nil leaves them unmounted.
	Resources *resource.Service
	// Skills stores skill bundles (PushSkillBundle); nil disables pushing.
	Skills *skills.Store
	// SkillSources fetches the git and OCI sources Skills name (ADR 0076);
	// nil refuses Skills with a source.
	SkillSources *skills.Fetcher
	// CheckRules stores pack check rules (PushCheckRules); nil disables
	// pushing.
	CheckRules *checkrules.Store
	// Auth authenticates requests; nil disables authentication.
	Auth *authn.Auth
	// AuthWeb serves sign-in under /auth/; nil leaves it unmounted.
	AuthWeb http.Handler
	// SCIM serves provisioning under /scim/v2/ with its own bearer token
	// (ADR 0048); nil leaves it unmounted.
	SCIM http.Handler
	// Authorizer answers WhoAmI's org-admin question.
	Authorizer authz.Authorizer
	// Runs serves RunService and InboxService; nil leaves them unmounted.
	Runs *runs.Service
	// Runners serves RunnerService and the runner part of AdminService;
	// nil leaves RunnerService unmounted.
	Runners *runnerapi.Service
	// UI serves the browser UI for GET requests outside the API; nil
	// leaves it unmounted. It is public: it holds no data, and the API
	// behind it authenticates every call.
	UI http.Handler
	// Metrics serves MetricsService; nil leaves it unmounted.
	Metrics *metrics.Service
	// Deliveries serves the event-delivery part of AdminService.
	Deliveries *deliveries.Service
	// SCM resolves providers for inbound webhooks under /hooks/; nil leaves
	// them unmounted.
	SCM runs.SCMResolver
	// Chat resolves providers for chat callbacks under /chat/ (ADR 0037);
	// nil leaves them unmounted.
	Chat runs.ChatResolver
	// Trackers resolves issue tracker providers whose webhooks arrive
	// under /hooks/ too (ADR 0039); nil serves SCM webhooks only.
	Trackers runs.TrackerResolver
	// Knowledge serves KnowledgeService (ADR 0026); nil leaves it unmounted.
	Knowledge *knowledge.Service
	// Identity serves IdentityService; nil leaves it unmounted.
	Identity *identity.Service
}

// Server serves the Connect API over HTTP/1.1 and cleartext HTTP/2 (for gRPC clients).
type Server struct {
	http     *http.Server
	listener net.Listener
	log      *slog.Logger
}

// Listen binds the listen address. Use Addr to learn the port when listen ends in ":0".
func Listen(ctx context.Context, listen string, deps Deps) (*Server, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", listen, err)
	}
	mux := http.NewServeMux()
	mux.Handle(bloomeryv1connect.NewHealthServiceHandler(api.NewHealthHandler(deps.DB, deps.Version, deps.Log)))
	if deps.Resources != nil {
		rh := api.NewResourceHandler(deps.Resources, deps.Log).WithSkills(deps.Skills).WithSkillSources(deps.SkillSources).WithCheckRules(deps.CheckRules)
		mux.Handle(bloomeryv1connect.NewResourceServiceHandler(rh))
		mux.Handle(bloomeryv1connect.NewAdminServiceHandler(api.NewAdminHandler(rh, deps.Runners, deps.Deliveries)))
	}
	if deps.Runs != nil {
		h := api.NewRunHandler(deps.Runs, deps.Log)
		mux.Handle(bloomeryv1connect.NewRunServiceHandler(h))
		mux.Handle(bloomeryv1connect.NewInboxServiceHandler(h))
		mux.Handle(bloomeryv1connect.NewEvidenceServiceHandler(api.NewEvidenceHandler(deps.Runs, deps.Log)))
	}

	if deps.Identity != nil {
		mux.Handle(bloomeryv1connect.NewIdentityServiceHandler(api.NewIdentityHandler(deps.Identity, deps.Log)))
	}
	if deps.Knowledge != nil {
		mux.Handle(bloomeryv1connect.NewKnowledgeServiceHandler(api.NewKnowledgeHandler(deps.Knowledge, deps.Log)))
	}
	if deps.Metrics != nil {
		mux.Handle(bloomeryv1connect.NewMetricsServiceHandler(api.NewMetricsHandler(deps.Metrics, deps.Log)))
	}

	var creds *authn.Credentials
	if deps.Auth != nil {
		creds = deps.Auth.Credentials
	}
	mux.Handle(bloomeryv1connect.NewAuthServiceHandler(api.NewAuthHandler(creds, deps.Authorizer, deps.Log)))
	public := []string{"/" + bloomeryv1connect.HealthServiceName + "/"}
	if deps.AuthWeb != nil {
		mux.Handle(authn.AuthPrefix, deps.AuthWeb)
		public = append(public, authn.AuthPrefix)
	}
	if deps.SCIM != nil {
		mux.Handle(scim.Prefix, deps.SCIM)
		public = append(public, scim.Prefix)
	}
	if deps.Runs != nil && deps.SCM != nil {
		// Providers authenticate inbound webhooks themselves (DESIGN §21);
		// the generic CI webhook checks the project's secret (ADR 0057).
		mux.Handle(api.HooksPrefix, api.NewHooksHandler(deps.Runs, deps.SCM, deps.Trackers, deps.Log))
		public = append(public, api.HooksPrefix)
	}
	if deps.Runs != nil && deps.Chat != nil {
		// Providers authenticate chat callbacks themselves (ADR 0037).
		mux.Handle(api.ChatPrefix, api.NewChatHandler(deps.Runs, deps.Chat, deps.Log))
		public = append(public, api.ChatPrefix)
	}
	if deps.Runners != nil {
		// Runners authenticate with their own credential, not a user token.
		path, h := bloomeryv1connect.NewRunnerServiceHandler(api.NewRunnerHandler(deps.Runners, deps.Log))
		mux.Handle(path, api.RunnerAuth(deps.Runners, h))
		public = append(public, path)
	}

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &Server{
		http: &http.Server{
			Handler:           withUI(deps.UI, authn.Middleware(deps.Auth, public, mux)),
			ReadHeaderTimeout: readHeaderTimeout,
			Protocols:         protocols,
			ErrorLog:          slog.NewLogLogger(deps.Log.Handler(), slog.LevelWarn),
		},
		listener: ln,
		log:      deps.Log,
	}, nil
}

// withUI sends browser page loads to ui and everything else to api.
func withUI(ui, api http.Handler) http.Handler {
	if ui == nil {
		return api
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && isUIPath(r.URL.Path) {
			ui.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}

// isUIPath is false for API, auth, webhook and gRPC paths.
func isUIPath(p string) bool {
	for _, prefix := range []string{"/bloomery.", "/grpc.", authn.AuthPrefix, api.HooksPrefix, api.ChatPrefix, scim.Prefix} {
		if strings.HasPrefix(p, prefix) {
			return false
		}
	}
	return true
}

// Addr returns the bound address.
func (s *Server) Addr() net.Addr { return s.listener.Addr() }

// Serve blocks until ctx is canceled, then shuts down gracefully.
func (s *Server) Serve(ctx context.Context) error {
	errc := make(chan error, 1)
	go func() { errc <- s.http.Serve(s.listener) }()

	select {
	case err := <-errc:
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
	}

	s.log.InfoContext(ctx, "shutting down http server")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown http: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve http: %w", err)
	}
	return nil
}
