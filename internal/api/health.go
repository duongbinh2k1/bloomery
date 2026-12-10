package api

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
)

// healthPingTimeout bounds how long a health check waits for the database.
const healthPingTimeout = 2 * time.Second

// Pinger reports whether a dependency (the database) is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// HealthHandler implements bloomery.v1.HealthService.
type HealthHandler struct {
	db      Pinger
	version string
	log     *slog.Logger
}

var _ bloomeryv1connect.HealthServiceHandler = (*HealthHandler)(nil)

// NewHealthHandler returns a HealthService handler that reports NOT_SERVING
// when db cannot be pinged.
func NewHealthHandler(db Pinger, version string, log *slog.Logger) *HealthHandler {
	return &HealthHandler{db: db, version: version, log: log}
}

// Check reports SERVING when the database answers a ping, NOT_SERVING otherwise.
// An unreachable database is a status, not an RPC error, so probes can read it.
func (h *HealthHandler) Check(ctx context.Context, _ *connect.Request[bloomeryv1.CheckRequest]) (*connect.Response[bloomeryv1.CheckResponse], error) {
	ctx, cancel := context.WithTimeout(ctx, healthPingTimeout)
	defer cancel()

	status := bloomeryv1.CheckResponse_STATUS_SERVING
	if err := h.db.Ping(ctx); err != nil {
		h.log.WarnContext(ctx, "health check: database unreachable", "error", err)
		status = bloomeryv1.CheckResponse_STATUS_NOT_SERVING
	}
	return connect.NewResponse(&bloomeryv1.CheckResponse{Status: status, Version: h.version}), nil
}
