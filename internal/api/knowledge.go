package api

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
)

// KnowledgeHandler serves KnowledgeService (ADR 0026).
type KnowledgeHandler struct {
	svc *knowledge.Service
	log *slog.Logger
}

// NewKnowledgeHandler returns the handler.
func NewKnowledgeHandler(svc *knowledge.Service, log *slog.Logger) *KnowledgeHandler {
	return &KnowledgeHandler{svc: svc, log: log}
}

// SearchKnowledge implements KnowledgeService.SearchKnowledge.
func (h *KnowledgeHandler) SearchKnowledge(ctx context.Context, req *connect.Request[bloomeryv1.SearchKnowledgeRequest]) (*connect.Response[bloomeryv1.SearchKnowledgeResponse], error) {
	m := req.Msg
	ps, err := h.svc.Search(ctx, actor(ctx), knowledge.Query{Project: m.GetProject(), Text: m.GetQuery(), Sources: m.GetSources(), Limit: int(m.GetLimit())})
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.SearchKnowledgeResponse{Passages: passagesPB(ps)}), nil
}

func passagesPB(ps []knowledge.Passage) []*bloomeryv1.KnowledgePassage {
	out := make([]*bloomeryv1.KnowledgePassage, len(ps))
	for i, p := range ps {
		out[i] = &bloomeryv1.KnowledgePassage{Source: p.Source, SourceScope: p.Scope, DocumentId: p.DocID, Title: p.Title,
			Uri: p.URI, Version: p.Version, Digest: p.Digest, Heading: p.Heading, Text: p.Text, Score: p.Score}
	}
	return out
}

// ListKnowledgeSources implements KnowledgeService.ListKnowledgeSources.
func (h *KnowledgeHandler) ListKnowledgeSources(ctx context.Context, req *connect.Request[bloomeryv1.ListKnowledgeSourcesRequest]) (*connect.Response[bloomeryv1.ListKnowledgeSourcesResponse], error) {
	srcs, err := h.svc.ListSources(ctx, actor(ctx), req.Msg.GetProject())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out := &bloomeryv1.ListKnowledgeSourcesResponse{Sources: make([]*bloomeryv1.KnowledgeSourceStatus, len(srcs))}
	for i, s := range srcs {
		st := &bloomeryv1.KnowledgeSourceStatus{Name: s.Source.Name, Scope: s.Source.Scope, Connector: s.Source.Spec.Connector,
			Classification: s.Source.Spec.ClassificationOf(), Shared: s.Source.Shared, Denied: s.Denied, Documents: int32(s.Documents), //nolint:gosec // bounded by MaxDocuments
			LastError: s.LastError, Description: s.Source.Spec.Description}
		if !s.LastSynced.IsZero() {
			st.LastSyncedAt = timestamppb.New(s.LastSynced)
		}
		if !s.NextSync.IsZero() {
			st.NextSyncAt = timestamppb.New(s.NextSync)
		}
		out.Sources[i] = st
	}
	return connect.NewResponse(out), nil
}

// SyncKnowledgeSource implements KnowledgeService.SyncKnowledgeSource.
func (h *KnowledgeHandler) SyncKnowledgeSource(ctx context.Context, req *connect.Request[bloomeryv1.SyncKnowledgeSourceRequest]) (*connect.Response[bloomeryv1.SyncKnowledgeSourceResponse], error) {
	if err := h.svc.RequestSync(ctx, actor(ctx), req.Msg.GetScope(), req.Msg.GetName()); err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.SyncKnowledgeSourceResponse{}), nil
}
