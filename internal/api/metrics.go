package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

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
	if err != nil {
		return nil, h.metricsError(ctx, "process metrics", err)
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

// AIInventory implements MetricsService.
func (h *MetricsHandler) AIInventory(ctx context.Context, req *connect.Request[bloomeryv1.AIInventoryRequest]) (*connect.Response[bloomeryv1.AIInventoryResponse], error) {
	m := req.Msg
	f := metrics.Filter{Project: m.GetProject()}
	if m.Since != nil {
		f.Since = m.GetSince().AsTime()
	}
	if m.Until != nil {
		f.Until = m.GetUntil().AsTime()
	}
	items, err := h.svc.Inventory(ctx, actor(ctx), f)
	if err != nil {
		return nil, h.metricsError(ctx, "ai inventory", err)
	}
	out := &bloomeryv1.AIInventoryResponse{Items: make([]*bloomeryv1.InventoryItem, 0, len(items))}
	for _, it := range items {
		pi := &bloomeryv1.InventoryItem{Project: it.Project, Kind: it.Kind, Name: it.Name, Version: it.Version,
			Providers: it.Providers, Tasks: it.Tasks, Runs: it.Runs,
			FirstUsed: timestamppb.New(it.FirstUsed), LastUsed: timestamppb.New(it.LastUsed)}
		for _, a := range it.Approvals {
			pi.Approvals = append(pi.Approvals, &bloomeryv1.InventoryApproval{Scope: a.Scope, ApprovedBy: a.By,
				ApprovedAt: timestamppb.New(a.At)})
		}
		out.Items = append(out.Items, pi)
	}
	return connect.NewResponse(out), nil
}

// metricsError maps a metrics.Service error to a Connect error.
func (h *MetricsHandler) metricsError(ctx context.Context, what string, err error) error {
	switch {
	case errors.Is(err, metrics.ErrForbidden):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, metrics.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err)
	default:
		h.log.ErrorContext(ctx, what, "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
}
