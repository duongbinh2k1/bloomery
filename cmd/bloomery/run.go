package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/duongbinh/bloomery/internal/resource"
	"github.com/duongbinh/bloomery/internal/server"
	"github.com/duongbinh/bloomery/internal/store"
)

// signalContext is canceled on SIGINT or SIGTERM.
func signalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// runServer opens the store and serves until ctx is canceled.
// onListening, if set, receives the bound address once the server accepts connections.
func runServer(ctx context.Context, listen, databaseURL string, log *slog.Logger, onListening func(addr string)) error {
	st, err := store.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := resource.NewService(st, resource.Options{})
	srv, err := server.Listen(ctx, listen, server.Deps{DB: st, Version: version, Log: log, Resources: svc})
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "server listening", "addr", srv.Addr().String(), "version", version)
	if onListening != nil {
		onListening(srv.Addr().String())
	}
	return srv.Serve(ctx)
}
