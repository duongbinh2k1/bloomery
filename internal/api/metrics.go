package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/metrics"
)

// MetricsHandler implements MetricsService.
type MetricsHandler struct {
	svc *metrics.Service
	log *slog.Logger
}

var _ bloomeryv1connect.MetricsServiceHandler = (*MetricsHandler)(nil)

// NewMetricsHandler returns a MetricsHandler.
func NewMetricsHandler(svc *metrics.Service, log *slog.Logger) *MetricsHandler {
	return &MetricsHandler{svc: svc, log: log}
}

// ProcessMetrics implements MetricsService.
func (h *MetricsHandler) ProcessMetrics(ctx context.Context, req *connect.Request[bloomeryv1.ProcessMetricsRequest]) (*connect.Response[bloomeryv1.ProcessMetricsResponse], error) {
	m := req.Msg
	f := metrics.Filter{Project: m.GetProject(), Workflow: m.GetWorkflow(), Pack: m.GetPack()}
	if m.Since != nil {
		f.Since = m.GetSince().AsTime()
	}
	if m.Until != nil {
		f.Until = m.GetUntil().AsTime()
	}
	p, err := h.svc.Process(ctx, actor(ctx), f)
	switch {
	case errors.Is(err, metrics.ErrForbidden):
		return nil, connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, metrics.ErrInvalid):
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	case err != nil:
		h.log.ErrorContext(ctx, "process metrics", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	val := func(v metrics.Value) *bloomeryv1.MetricValue {
		if !v.OK {
			return nil
		}
		return &bloomeryv1.MetricValue{Value: v.Value, Samples: v.Samples}
	}
	return connect.NewResponse(&bloomeryv1.ProcessMetricsResponse{
		Runs: p.Runs, SucceededRuns: p.SucceededRuns, AcceptedRuns: p.AcceptedRuns, TotalCostUsd: p.TotalCostUSD,
		FirstPassRate: val(p.FirstPassRate), ReworkAvg: val(p.ReworkAvg), ApprovalWaitSeconds: val(p.ApprovalWait),
		LeadTimeSeconds: val(p.LeadTime), CostPerAcceptedUsd: val(p.CostPerAccepted), AutoRate: val(p.AutoRate),
	}), nil
}
