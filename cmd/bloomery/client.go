package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	api "github.com/duongbinh/bloomery/pkg/resource"
)

const (
	envServer     = "BLOOMERY_SERVER"
	defaultServer = "http://127.0.0.1:8080"
)

// serverFlag adds --server to cmd and returns a function that builds clients.
func serverFlag(cmd *cobra.Command) func() clients {
	var server string
	cmd.Flags().StringVar(&server, "server", "", "Bloomery server URL (default $"+envServer+" or "+defaultServer+")")
	return func() clients {
		url := server
		if url == "" {
			url = os.Getenv(envServer)
		}
		if url == "" {
			url = defaultServer
		}
		url = strings.TrimRight(url, "/")
		return clients{
			resources: bloomeryv1connect.NewResourceServiceClient(http.DefaultClient, url),
			admin:     bloomeryv1connect.NewAdminServiceClient(http.DefaultClient, url),
		}
	}
}

type clients struct {
	resources bloomeryv1connect.ResourceServiceClient
	admin     bloomeryv1connect.AdminServiceClient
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
