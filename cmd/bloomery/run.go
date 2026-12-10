package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/duongbinh/bloomery/internal/authn"
	"github.com/duongbinh/bloomery/internal/authz"
	"github.com/duongbinh/bloomery/internal/resource"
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
	srv, err := server.Listen(ctx, cfg.Listen, server.Deps{DB: st, Version: version, Log: log, Resources: svc, Users: cfg.Users})
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "server listening", "addr", srv.Addr().String(), "version", version)
	if onListening != nil {
		onListening(srv.Addr().String())
	}
	return srv.Serve(ctx)
}
