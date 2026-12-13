package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/outbox/deliveries"
	"github.com/duongbinh2k1/bloomery/internal/secrets"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin" // register builtin plugins

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/checkrules"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/retention"
	"github.com/duongbinh2k1/bloomery/internal/runnerapi"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/internal/scim"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/webui"
)

// signalContext is canceled on SIGINT or SIGTERM.
func signalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// serveConfig is what runServer needs.
type serveConfig struct {
	Listen string
	// PublicURL is where people reach the UI; issue replies link to it.
	PublicURL   string
	DatabaseURL string
	// DirectDatabaseURL is for the engine's listener; empty uses DatabaseURL.
	DirectDatabaseURL string
	// Users authenticates callers; nil disables authentication and authorization.
	Users *authn.Users
	// SCM and ArtifactStore configure plugins; zero values take the
	// server defaults (local SCM, fs artifacts under ./.bloomery/artifacts).
	SCM           map[string]map[string]any
	ArtifactStore server.PluginConfig
	// Chat configures chat providers for approval requests (ADR 0037).
	Chat map[string]map[string]any
	// Trackers configures issue tracker providers (ADR 0039).
	Trackers map[string]map[string]any
	// ChatPoll overrides how often chat messages are checked (tests).
	ChatPoll time.Duration
	// TrackerPoll overrides how often tickets are synced (tests).
	TrackerPoll time.Duration
	// Knowledge configures knowledge connectors (ADR 0026).
	Knowledge server.KnowledgeConfig
	// SkillSources bounds the git and OCI sources of Skills (ADR 0076).
	SkillSources skills.SourcesConfig
	// KnowledgePoll overrides how often due sources are looked for (tests).
	KnowledgePoll time.Duration
	// Signer signs attestations; zero means the file signer at
	// ./.bloomery/server-key.pem.
	Signer server.PluginConfig
	// Gateway issues per-task model keys; unset means passthrough.
	Gateway server.PluginConfig
	// Plugins declares out-of-process plugins (DESIGN §23.2); PluginTrust
	// lets PluginInstall resources add more (§23.3).
	Plugins     map[string]pluginhost.External
	PluginTrust server.PluginTrustConfig
	// Secrets maps secret names to stores (ADR 0038).
	Secrets secrets.Config
	// CheckpointInterval is how often audit checkpoints are signed; zero
	// means audit.DefaultCheckpointInterval.
	CheckpointInterval time.Duration
	// EventSinks and Events configure event delivery (DESIGN §21).
	EventSinks []server.EventSinkConfig
	Events     server.EventsConfig
	Telemetry  telemetry.Config
	// Retention bounds how long bookkeeping rows are kept (ADR 0071).
	Retention server.RetentionConfig
	// RunnerLease overrides the lease duration (tests and demos).
	RunnerLease time.Duration
	// ScheduleTick overrides how often schedules are checked (tests).
	ScheduleTick time.Duration
	// OIDC enables browser sign-in with an OpenID Connect provider.
	OIDC *authn.OIDCConfig
	// SCIM serves SCIM provisioning (ADR 0048).
	SCIM *scim.Config
	// TokenLogin lets browsers sign in by pasting a token (dev).
	TokenLogin bool
	// SessionTTL is the browser session lifetime; zero means 12h.
	SessionTTL time.Duration
}

// authEnabled is false only when neither users nor OIDC are configured.
func (c serveConfig) authEnabled() bool { return c.Users != nil || c.OIDC != nil }

// runServer opens the store and serves until ctx is canceled.
// onListening, if set, receives the bound address once the server accepts connections.
func runServer(ctx context.Context, cfg serveConfig, log *slog.Logger, onListening func(addr string)) error {
	shutdownTracing, err := telemetry.Setup(ctx, cfg.Telemetry, "bloomery-server")
	if err != nil {
		return err
	}
	defer func() { _ = shutdownTracing(context.WithoutCancel(ctx)) }()
	st, err := store.Open(ctx, cfg.DatabaseURL, store.WithDirectURL(cfg.DirectDatabaseURL))
	if err != nil {
		return err
	}
	defer st.Close()

	var az authz.Authorizer = authz.AllowAll{}
	rbac := &authz.RBAC{}
	if cfg.authEnabled() {
		if cfg.Users != nil {
			rbac.OrgAdmins = cfg.Users.OrgAdmins()
		}
		az = rbac
	} else {
		log.WarnContext(ctx, "authentication is disabled: every caller may do everything")
	}
	secretsRes, err := secrets.New(ctx, cfg.Secrets, log)
	if err != nil {
		return err
	}
	host := secretsRes.Host()
	if cfg.ArtifactStore.Plugin == "" {
		cfg.ArtifactStore = server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": server.DefaultArtifactDir}}
	}
	arts, err := server.NewArtifactStore(ctx, host, cfg.ArtifactStore)
	if err != nil {
		return err
	}
	skillStore := skills.NewStore(arts)
	var skillFetcher *skills.Fetcher
	if cfg.SkillSources.Enabled() {
		if skillFetcher, err = skills.NewFetcher(cfg.SkillSources, host); err != nil {
			return err
		}
	}
	ruleStore := checkrules.NewStore(arts)
	connectors, err := server.NewKnowledgeConnectors(ctx, host, cfg.Knowledge.Connectors)
	if err != nil {
		return err
	}
	svc := resource.NewService(st, resource.Options{Authorizer: az,
		Hooks: []resource.AdmissionHook{skillStore, ruleStore, knowledge.Connectors(connectors)}})
	rbac.Source = svc
	if cfg.Signer.Plugin == "" {
		cfg.Signer = server.DefaultSigner(server.DefaultServerKey)
	}
	plugins, err := openPlugins(ctx, svc, cfg, secretsRes, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := plugins.Close(); err != nil {
			log.WarnContext(ctx, "stop plugins", "error", err)
		}
	}()
	sg, err := server.NewSigner(ctx, plugins, cfg.Signer)
	if err != nil {
		return err
	}
	attester := attest.New(sg)
	if err := st.InTx(ctx, func(q *db.Queries) error { return attester.RegisterKey(ctx, q, time.Now()) }); err != nil {
		return err
	}
	eng, err := engine.New(st, engine.Options{Log: log, Attester: attester})
	if err != nil {
		return err
	}
	cpCtx, stopCheckpoints := context.WithCancel(ctx)
	cpDone := make(chan struct{})
	go func() { audit.RunCheckpoints(cpCtx, st, sg, cfg.CheckpointInterval, log); close(cpDone) }()
	defer func() { stopCheckpoints(); <-cpDone }()
	sinks, err := server.NewEventSinks(ctx, host, cfg.EventSinks)
	if err != nil {
		return err
	}
	disp, err := outbox.NewDispatcher(st, sinks, outbox.Options{Source: cfg.Events.Source, PollInterval: cfg.Events.PollInterval,
		Retry: outbox.Retry{Base: cfg.Events.RetryBase, Max: cfg.Events.RetryMax, For: cfg.Events.RetryFor}, Log: log})
	if err != nil {
		return err
	}
	evCtx, stopEvents := context.WithCancel(ctx)
	evDone := make(chan struct{})
	go func() { disp.Run(evCtx); close(evDone) }()
	defer func() { stopEvents(); <-evDone }()
	pruner := retention.New(st, retention.Options{Events: cfg.Retention.Events, IdempotencyKeys: cfg.Retention.IdempotencyKeys, Log: log})
	pruneCtx, stopPrune := context.WithCancel(ctx)
	pruneDone := make(chan struct{})
	go func() { pruner.Run(pruneCtx); close(pruneDone) }()
	defer func() { stopPrune(); <-pruneDone }()
	if cfg.SCM == nil {
		cfg.SCM = map[string]map[string]any{"local": {}}
	}
	scmFor, err := server.NewSCMResolver(ctx, plugins, cfg.SCM)
	if err != nil {
		return err
	}
	gw, err := server.NewGateway(ctx, plugins, cfg.Gateway)
	if err != nil {
		return err
	}
	knowSvc := knowledge.New(st, svc, az, connectors, log, nil)
	runners := runnerapi.New(st, az, arts, runnerapi.SCMResolver(scmFor),
		runnerapi.Options{Lease: cfg.RunnerLease, Gateway: gw, Host: host, Knowledge: knowSvc, Lessons: knowSvc}, log)
	var auth *authn.Auth
	var authWeb, scimHandler http.Handler
	if cfg.SCIM != nil {
		if !cfg.authEnabled() {
			return errors.New("auth.scim needs authentication to be configured")
		}
		if scimHandler, err = scim.NewHandler(ctx, scim.New(st), *cfg.SCIM, secretsRes, log); err != nil {
			return err
		}
	}
	if cfg.authEnabled() {
		creds := authn.NewCredentials(st, cfg.SessionTTL)
		auth = &authn.Auth{Users: cfg.Users, Credentials: creds}
		if authWeb, err = authn.NewWeb(ctx, authn.WebConfig{Credentials: creds, Users: cfg.Users, OIDC: cfg.OIDC,
			TokenLogin: cfg.TokenLogin, Secrets: secretsRes, Log: log}); err != nil {
			return err
		}
	}
	chatFor, err := server.NewChatResolver(ctx, host, cfg.Chat)
	if err != nil {
		return err
	}
	trackerFor, err := server.NewTrackerResolver(ctx, host, cfg.Trackers, cfg.SCM)
	if err != nil {
		return err
	}
	ids := identity.New(st, az)
	runSvc := runs.New(st, svc, az, nil, runs.WithSCM(runs.SCMResolver(scmFor)), runs.WithArtifacts(arts),
		runs.WithIssueTriggers(ids, cfg.PublicURL, log), runs.WithChat(runs.ChatResolver(chatFor)),
		runs.WithTrackers(runs.TrackerResolver(trackerFor)), runs.WithSecrets(host))
	var trackerDeps runs.TrackerResolver
	if len(cfg.Trackers) > 0 {
		trackerDeps = runs.TrackerResolver(trackerFor)
	}
	var chatDeps runs.ChatResolver
	if len(cfg.Chat) > 0 {
		chatDeps = runs.ChatResolver(chatFor)
	}
	srv, err := server.Listen(ctx, cfg.Listen, server.Deps{DB: st, Version: version, Log: log, Resources: svc, Skills: skillStore, SkillSources: skillFetcher, CheckRules: ruleStore,
		Auth: auth, AuthWeb: authWeb, SCIM: scimHandler, Authorizer: az, Metrics: metrics.New(st, az), UI: webui.Handler(),
		Runs: runSvc, Runners: runners,
		Deliveries: deliveries.New(st, az), SCM: runs.SCMResolver(scmFor), Chat: chatDeps, Trackers: trackerDeps, Identity: ids, Knowledge: knowSvc})
	if err != nil {
		return err
	}
	mrCtx, stopMR := context.WithCancel(ctx)
	mrDone := make(chan struct{})
	go func() { runs.NewMRCommenter(st, runs.SCMResolver(scmFor), 0, log).Run(mrCtx); close(mrDone) }()
	defer func() { stopMR(); <-mrDone }()
	checkCtx, stopChecks := context.WithCancel(ctx)
	checkDone := make(chan struct{})
	go func() {
		runs.NewMRChecker(st, runs.SCMResolver(scmFor), cfg.PublicURL, 0, log).Run(checkCtx)
		close(checkDone)
	}()
	defer func() { stopChecks(); <-checkDone }()
	if len(cfg.Chat) > 0 {
		chatCtx, stopChat := context.WithCancel(ctx)
		chatDone := make(chan struct{})
		go func() { runs.NewChatNotifier(runSvc, cfg.ChatPoll, log).Run(chatCtx); close(chatDone) }()
		defer func() { stopChat(); <-chatDone }()
	}
	// Always: lessons sources (ADR 0026) need no configured connector.
	kCtx, stopKnowledge := context.WithCancel(ctx)
	kDone := make(chan struct{})
	go func() { knowSvc.Run(kCtx, cfg.KnowledgePoll); close(kDone) }()
	defer func() { stopKnowledge(); <-kDone }()
	if len(cfg.Trackers) > 0 {
		trCtx, stopTrackers := context.WithCancel(ctx)
		trDone := make(chan struct{})
		go func() { runs.NewTrackerSync(runSvc, cfg.TrackerPoll, log).Run(trCtx); close(trDone) }()
		defer func() { stopTrackers(); <-trDone }()
	}
	schedCtx, stopSchedules := context.WithCancel(ctx)
	schedDone := make(chan struct{})
	go func() { runs.NewScheduler(runSvc, cfg.ScheduleTick, log).Run(schedCtx); close(schedDone) }()
	defer func() { stopSchedules(); <-schedDone }()
	settleCtx, stopSettle := context.WithCancel(ctx)
	settleDone := make(chan struct{})
	go func() { runners.RunLeaseUpkeep(settleCtx, 0); close(settleDone) }()
	defer func() { stopSettle(); <-settleDone }()
	actionsCtx, stopActions := context.WithCancel(ctx)
	actionsDone := make(chan struct{})
	go func() { runners.RunActions(actionsCtx); close(actionsDone) }()
	defer func() { stopActions(); <-actionsDone }()
	// An engine that cannot start (a listener behind a transaction-mode
	// pooler, DESIGN §9.2) stops the server with its error: serving
	// requests that no engine would act on hides the misconfiguration.
	serveCtx, stopServe := context.WithCancelCause(ctx)
	defer stopServe(nil)
	engineCtx, stopEngine := context.WithCancel(ctx)
	engineDone := make(chan error, 1)
	go func() {
		err := eng.Run(engineCtx)
		if err != nil {
			stopServe(err)
		}
		engineDone <- err
	}()
	defer func() {
		stopEngine() // also when Serve fails before ctx ends
		// An engine error has already stopped Serve and is returned below.
		if err := <-engineDone; err != nil {
			log.DebugContext(ctx, "engine stopped", "error", err)
		}
	}()
	log.InfoContext(ctx, "server listening", "addr", srv.Addr().String(), "version", version)
	if onListening != nil {
		onListening(srv.Addr().String())
	}
	err = srv.Serve(serveCtx)
	if cause := context.Cause(serveCtx); ctx.Err() == nil && cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

// openPlugins merges the plugins declared in server.yaml with the
// PluginInstall resources; a name may come from only one of them.
func openPlugins(ctx context.Context, svc *resource.Service, cfg serveConfig, sec plugin.Secrets, log *slog.Logger) (*pluginhost.Host, error) {
	installed, err := server.PluginInstalls(ctx, svc, cfg.PluginTrust.PublicKeys, log)
	if err != nil {
		return nil, err
	}
	all := make(map[string]pluginhost.External, len(cfg.Plugins)+len(installed))
	maps.Copy(all, cfg.Plugins)
	for name, e := range installed {
		if _, dup := all[name]; dup {
			return nil, fmt.Errorf("plugin %q is declared in server.yaml and as a PluginInstall", name)
		}
		all[name] = e
	}
	dir := cfg.PluginTrust.CacheDir
	if dir == "" {
		dir = server.DefaultPluginCacheDir
	}
	return pluginhost.New(all, pluginhost.Options{CacheDir: dir, Secrets: sec})
}
