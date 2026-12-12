package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/authz"
)

// AuthHandler serves AuthService.
type AuthHandler struct {
	creds *authn.Credentials
	az    authz.Authorizer
	log   *slog.Logger
}

// NewAuthHandler returns the handler; creds nil means token management is
// unavailable (no database).
func NewAuthHandler(creds *authn.Credentials, az authz.Authorizer, log *slog.Logger) *AuthHandler {
	return &AuthHandler{creds: creds, az: az, log: log}
}

// WhoAmI implements AuthService.WhoAmI.
func (h *AuthHandler) WhoAmI(ctx context.Context, _ *connect.Request[bloomeryv1.WhoAmIRequest]) (*connect.Response[bloomeryv1.WhoAmIResponse], error) {
	sub := authn.SubjectFrom(ctx)
	admin := false
	if h.az != nil {
		d, err := h.az.Authorize(ctx, sub, authz.ActionRunnerAdmin, authz.Target{Kind: "runners"})
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, errors.New("authorize"))
		}
		admin = d.Allowed
	}
	var groups []string
	if h.creds != nil {
		g, err := h.creds.Groups(ctx, sub.ID)
		if err != nil {
			h.log.ErrorContext(ctx, "whoami groups", "error", err)
			return nil, connect.NewError(connect.CodeInternal, errors.New("load groups"))
		}
		groups = g
	}
	return connect.NewResponse(&bloomeryv1.WhoAmIResponse{User: sub.ID, Method: authn.MethodFrom(ctx), OrgAdmin: admin, Groups: groups}), nil
}

func (h *AuthHandler) needCreds() error {
	if h.creds == nil {
		return connect.NewError(connect.CodeUnimplemented, errors.New("personal API tokens need authentication enabled"))
	}
	return nil
}

// CreateAPIToken implements AuthService.CreateAPIToken.
func (h *AuthHandler) CreateAPIToken(ctx context.Context, req *connect.Request[bloomeryv1.CreateAPITokenRequest]) (*connect.Response[bloomeryv1.CreateAPITokenResponse], error) {
	if err := h.needCreds(); err != nil {
		return nil, err
	}
	days := req.Msg.GetTtlDays()
	if days < 0 || days > int32(authn.MaxTokenTTL/(24*time.Hour)) {
		return nil, invalidArgument("ttlDays", "must be between 0 and 365")
	}
	tok, info, err := h.creds.CreateToken(ctx, actor(ctx), req.Msg.GetName(), time.Duration(days)*24*time.Hour)
	if err != nil {
		if errors.Is(err, authn.ErrInvalid) {
			return nil, invalidArgument("name", err.Error())
		}
		if errors.Is(err, authn.ErrBlocked) {
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		}
		h.log.ErrorContext(ctx, "create api token", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("create token"))
	}
	return connect.NewResponse(&bloomeryv1.CreateAPITokenResponse{Token: tok, Info: toAPIToken(info)}), nil
}

// ListAPITokens implements AuthService.ListAPITokens.
func (h *AuthHandler) ListAPITokens(ctx context.Context, _ *connect.Request[bloomeryv1.ListAPITokensRequest]) (*connect.Response[bloomeryv1.ListAPITokensResponse], error) {
	if err := h.needCreds(); err != nil {
		return nil, err
	}
	toks, err := h.creds.ListTokens(ctx, actor(ctx))
	if err != nil {
		h.log.ErrorContext(ctx, "list api tokens", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("list tokens"))
	}
	out := &bloomeryv1.ListAPITokensResponse{}
	for _, t := range toks {
		out.Tokens = append(out.Tokens, toAPIToken(t))
	}
	return connect.NewResponse(out), nil
}

// RevokeAPIToken implements AuthService.RevokeAPIToken.
func (h *AuthHandler) RevokeAPIToken(ctx context.Context, req *connect.Request[bloomeryv1.RevokeAPITokenRequest]) (*connect.Response[bloomeryv1.RevokeAPITokenResponse], error) {
	if err := h.needCreds(); err != nil {
		return nil, err
	}
	err := h.creds.RevokeToken(ctx, actor(ctx), req.Msg.GetId())
	if errors.Is(err, authn.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("token not found"))
	}
	if err != nil {
		h.log.ErrorContext(ctx, "revoke api token", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("revoke token"))
	}
	return connect.NewResponse(&bloomeryv1.RevokeAPITokenResponse{}), nil
}

func toAPIToken(t authn.APIToken) *bloomeryv1.APIToken {
	out := &bloomeryv1.APIToken{Id: t.ID, Name: t.Name, CreatedAt: timestamppb.New(t.CreatedAt), ExpiresAt: timestamppb.New(t.ExpiresAt)}
	if t.RevokedAt != nil {
		out.RevokedAt = timestamppb.New(*t.RevokedAt)
	}
	if t.LastUsedAt != nil {
		out.LastUsedAt = timestamppb.New(*t.LastUsedAt)
	}
	return out
}
