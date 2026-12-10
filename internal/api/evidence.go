package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// EvidenceHandler serves EvidenceService.
type EvidenceHandler struct {
	svc *runs.Service
	log *slog.Logger
}

// NewEvidenceHandler returns an EvidenceService handler.
func NewEvidenceHandler(svc *runs.Service, log *slog.Logger) *EvidenceHandler {
	return &EvidenceHandler{svc: svc, log: log}
}

// GetAttestations implements EvidenceService.
func (h *EvidenceHandler) GetAttestations(ctx context.Context, req *connect.Request[bloomeryv1.GetAttestationsRequest]) (*connect.Response[bloomeryv1.GetAttestationsResponse], error) {
	b, err := h.svc.ExportBundle(ctx, actor(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out := make([]*bloomeryv1.Attestation, 0, len(b.Attestations))
	for _, a := range b.Attestations {
		env, err := json.Marshal(a.Envelope)
		if err != nil {
			return nil, toConnectError(ctx, h.log, fmt.Errorf("encode envelope: %w", err))
		}
		st, _ := evidence.ParseStatement(a.Envelope)
		out = append(out, &bloomeryv1.Attestation{Kind: a.Kind, Id: a.ID, PredicateType: st.PredicateType, Envelope: env})
	}
	return connect.NewResponse(&bloomeryv1.GetAttestationsResponse{Attestations: out}), nil
}

// ExportBundle implements EvidenceService.
func (h *EvidenceHandler) ExportBundle(ctx context.Context, req *connect.Request[bloomeryv1.ExportBundleRequest]) (*connect.Response[bloomeryv1.ExportBundleResponse], error) {
	b, err := h.svc.ExportBundle(ctx, actor(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return nil, toConnectError(ctx, h.log, fmt.Errorf("encode bundle: %w", err))
	}
	return connect.NewResponse(&bloomeryv1.ExportBundleResponse{Bundle: raw}), nil
}

// VerifyRun implements EvidenceService.
func (h *EvidenceHandler) VerifyRun(ctx context.Context, req *connect.Request[bloomeryv1.VerifyRunRequest]) (*connect.Response[bloomeryv1.VerifyRunResponse], error) {
	rep, err := h.svc.VerifyRun(ctx, actor(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return nil, toConnectError(ctx, h.log, fmt.Errorf("encode report: %w", err))
	}
	return connect.NewResponse(&bloomeryv1.VerifyRunResponse{Valid: rep.Valid, Report: raw}), nil
}
