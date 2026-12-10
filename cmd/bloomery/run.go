package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/duongbinh/bloomery/internal/authn"
	"github.com/duongbinh/bloomery/internal/authz"
	"github.com/duongbinh/bloomery/internal/engine"
	"github.com/duongbinh/bloomery/internal/resource"
	"github.com/duongbinh/bloomery/internal/runs"
	"github.com/duongbinh/bloomery/internal/server"
	"github.com/duongbinh/bloomery/internal/store"
)

// signalContext is canceled on SIGINT or SIGTERM.
func signalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// serveConfig is what runServer needs.
type serveConfig struct {
	Listen      string
	DatabaseURL string
	// Users authenticates callers; nil disables authentication and authorization.
	Users *authn.Users
}

// runServer opens the store and serves until ctx is canceled.
// onListening, if set, receives the bound address once the server accepts connections.
func runServer(ctx context.Context, cfg serveConfig, log *slog.Logger, onListening func(addr string)) error {
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	var az authz.Authorizer = authz.AllowAll{}
	rbac := &authz.RBAC{}
	if cfg.Users != nil {
		rbac.OrgAdmins = cfg.Users.OrgAdmins()
		az = rbac
	} else {
		log.WarnContext(ctx, "authentication is disabled: every caller may do everything")
	}
	svc := resource.NewService(st, resource.Options{Authorizer: az})
	rbac.Source = svc
	eng, err := engine.New(st, engine.Options{Log: log})
	if err != nil {
		return err
	}
	srv, err := server.Listen(ctx, cfg.Listen, server.Deps{DB: st, Version: version, Log: log, Resources: svc, Users: cfg.Users,
		Runs: runs.New(st, svc, az, nil)})
	if err != nil {
		return err
	}
	engineCtx, stopEngine := context.WithCancel(ctx)
	engineDone := make(chan error, 1)
	go func() { engineDone <- eng.Run(engineCtx) }()
	defer func() {
		stopEngine() // also when Serve fails before ctx ends
		if err := <-engineDone; err != nil {
			log.ErrorContext(ctx, "engine stopped", "error", err)
		}
	}()
	log.InfoContext(ctx, "server listening", "addr", srv.Addr().String(), "version", version)
	if onListening != nil {
		onListening(srv.Addr().String())
	}
	return srv.Serve(ctx)
}
