package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

const (
	envServer     = "BLOOMERY_SERVER"
	envToken      = "BLOOMERY_TOKEN"
	defaultServer = "http://127.0.0.1:8080"
	// devUsersFile is created by `bloomery dev` inside --dir.
	devUsersFile = "users.yaml"
)

// serverFlag adds --server, --token and --as to cmd and returns a function
// that builds clients.
func serverFlag(cmd *cobra.Command) func() (clients, error) {
	var server, token, as, usersFile string
	cmd.Flags().StringVar(&server, "server", "", "Bloomery server URL (default $"+envServer+" or "+defaultServer+")")
	cmd.Flags().StringVar(&token, "token", "", "bearer token (default $"+envToken+")")
	cmd.Flags().StringVar(&as, "as", "", "dev only: act as this user, reading its token from --users-file")
	cmd.Flags().StringVar(&usersFile, "users-file", filepath.Join(defaultDevDir, devUsersFile), "users file read by --as")
	return func() (clients, error) {
		url := server
		if url == "" {
			url = os.Getenv(envServer)
		}
		if url == "" {
			url = defaultServer
		}
		url = strings.TrimRight(url, "/")
		if token == "" {
			token = os.Getenv(envToken)
		}
		if as != "" {
			t, err := authn.TokenFor(usersFile, as)
			if err != nil {
				return clients{}, err
			}
			token = t
		}
		return clientsFor(url, token), nil
	}
}

// clientsFor builds API clients for url, authenticated with token if set.
func clientsFor(url, token string) clients {
	opts := []connect.ClientOption{}
	if token != "" {
		opts = append(opts, connect.WithInterceptors(bearer(token)))
	}
	return clients{
		resources: bloomeryv1connect.NewResourceServiceClient(http.DefaultClient, url, opts...),
		admin:     bloomeryv1connect.NewAdminServiceClient(http.DefaultClient, url, opts...),
		runs:      bloomeryv1connect.NewRunServiceClient(http.DefaultClient, url, opts...),
		inbox:     bloomeryv1connect.NewInboxServiceClient(http.DefaultClient, url, opts...),
		evidence:  bloomeryv1connect.NewEvidenceServiceClient(http.DefaultClient, url, opts...),
		identity:  bloomeryv1connect.NewIdentityServiceClient(http.DefaultClient, url, opts...),
		knowledge: bloomeryv1connect.NewKnowledgeServiceClient(http.DefaultClient, url, opts...),
		metrics:   bloomeryv1connect.NewMetricsServiceClient(http.DefaultClient, url, opts...),
		auth:      bloomeryv1connect.NewAuthServiceClient(http.DefaultClient, url, opts...),
	}
}

// bearer adds the Authorization header to every request, unary and streaming.
func bearer(token string) connect.Interceptor { return bearerInterceptor{"Bearer " + token} }

type bearerInterceptor struct{ value string }

func (b bearerInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", b.value)
		return next(ctx, req)
	}
}

func (b bearerInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", b.value)
		return conn
	}
}

func (b bearerInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

type clients struct {
	resources bloomeryv1connect.ResourceServiceClient
	admin     bloomeryv1connect.AdminServiceClient
	runs      bloomeryv1connect.RunServiceClient
	inbox     bloomeryv1connect.InboxServiceClient
	evidence  bloomeryv1connect.EvidenceServiceClient
	identity  bloomeryv1connect.IdentityServiceClient
	knowledge bloomeryv1connect.KnowledgeServiceClient
	metrics   bloomeryv1connect.MetricsServiceClient
	auth      bloomeryv1connect.AuthServiceClient
}

// rpcError adds the ErrorDetail messages of a Connect error to its text,
// one line per problem, so CLI users see every field that failed.
func rpcError(prefix string, err error) error {
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	var lines []string
	for _, d := range cerr.Details() {
		v, derr := d.Value()
		ed, ok := v.(*bloomeryv1.ErrorDetail)
		if derr != nil || !ok {
			continue
		}
		line := "  - "
		switch {
		case ed.GetPolicyField() != "":
			line += fmt.Sprintf("[%s] %s", ed.GetReason(), ed.GetMessage())
		case ed.GetField() != "":
			line += fmt.Sprintf("[%s] %s: %s", ed.GetReason(), ed.GetField(), ed.GetMessage())
		default:
			line += fmt.Sprintf("[%s] %s", ed.GetReason(), ed.GetMessage())
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return fmt.Errorf("%s: %s: %s", prefix, cerr.Code(), cerr.Message())
	}
	return fmt.Errorf("%s: %s\n%s", prefix, cerr.Code(), strings.Join(lines, "\n"))
}

// resolveKind accepts a kind in any letter case, e.g. "workflow" or "Workflow".
func resolveKind(s string) (string, error) {
	for _, k := range api.Kinds() {
		if strings.EqualFold(k, s) {
			return k, nil
		}
	}
	return "", fmt.Errorf("unknown kind %q (known: %s)", s, strings.Join(api.Kinds(), ", "))
}

func formatValue(v *structpb.Value) string {
	if v == nil {
		return "-"
	}
	// encoding/json, not protojson: protojson randomizes whitespace on purpose.
	raw, err := json.Marshal(v.AsInterface())
	if err != nil {
		return "?"
	}
	return string(raw)
}

func displayRef(r *bloomeryv1.Resource) string {
	return api.Object{Kind: r.GetKind(), Metadata: api.Metadata{Name: r.GetMetadata().GetName(), Scope: r.GetMetadata().GetScope()}}.Ref()
}
