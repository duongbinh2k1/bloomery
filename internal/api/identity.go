package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/identity"
)

// IdentityHandler serves IdentityService (ADR 0029).
type IdentityHandler struct {
	svc *identity.Service
	log *slog.Logger
}

// NewIdentityHandler returns the handler.
func NewIdentityHandler(svc *identity.Service, log *slog.Logger) *IdentityHandler {
	return &IdentityHandler{svc: svc, log: log}
}

// CreateLinkCode implements IdentityService.CreateLinkCode.
func (h *IdentityHandler) CreateLinkCode(ctx context.Context, req *connect.Request[bloomeryv1.CreateLinkCodeRequest]) (*connect.Response[bloomeryv1.CreateLinkCodeResponse], error) {
	c, err := h.svc.CreateCode(ctx, actor(ctx), req.Msg.GetProvider(), req.Msg.GetLogin())
	if err != nil {
		return nil, h.err(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.CreateLinkCodeResponse{Code: c.Code, Command: c.Command(),
		ExpiresAt: timestamppb.New(c.ExpiresAt), Login: c.Login}), nil
}

// ListLinks implements IdentityService.ListLinks.
func (h *IdentityHandler) ListLinks(ctx context.Context, req *connect.Request[bloomeryv1.ListLinksRequest]) (*connect.Response[bloomeryv1.ListLinksResponse], error) {
	links, err := h.svc.List(ctx, actor(ctx), req.Msg.GetAll())
	if err != nil {
		return nil, h.err(ctx, err)
	}
	out := &bloomeryv1.ListLinksResponse{}
	for _, l := range links {
		out.Links = append(out.Links, toIdentityLink(l))
	}
	return connect.NewResponse(out), nil
}

// Unlink implements IdentityService.Unlink.
func (h *IdentityHandler) Unlink(ctx context.Context, req *connect.Request[bloomeryv1.UnlinkRequest]) (*connect.Response[bloomeryv1.UnlinkResponse], error) {
	l, err := h.svc.Unlink(ctx, actor(ctx), req.Msg.GetProvider(), req.Msg.GetUser())
	if err != nil {
		return nil, h.err(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.UnlinkResponse{Link: toIdentityLink(l)}), nil
}

func (h *IdentityHandler) err(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, identity.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, identity.ErrForbidden):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, identity.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	}
	return toConnectError(ctx, h.log, err)
}

func toIdentityLink(l identity.Link) *bloomeryv1.IdentityLink {
	return &bloomeryv1.IdentityLink{Provider: l.Provider, Login: l.Login, User: l.User, LinkedAt: timestamppb.New(l.LinkedAt)}
}
