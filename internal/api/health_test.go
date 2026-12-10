package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

func newHealthServer(t *testing.T, db Pinger) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(bloomeryv1connect.NewHealthServiceHandler(
		NewHealthHandler(db, "v-test", slog.New(slog.DiscardHandler)),
	))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestHealthCheck(t *testing.T) {
	tests := []struct {
		name string
		db   Pinger
		want bloomeryv1.CheckResponse_Status
	}{
		{"database reachable", fakePinger{}, bloomeryv1.CheckResponse_STATUS_SERVING},
		{"database unreachable", fakePinger{err: errors.New("connection refused")}, bloomeryv1.CheckResponse_STATUS_NOT_SERVING},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newHealthServer(t, tt.db)
			client := bloomeryv1connect.NewHealthServiceClient(srv.Client(), srv.URL)

			resp, err := client.Check(t.Context(), connect.NewRequest(&bloomeryv1.CheckRequest{}))

			require.NoError(t, err)
			require.Equal(t, tt.want, resp.Msg.GetStatus())
			require.Equal(t, "v-test", resp.Msg.GetVersion())
		})
	}
}

// Mirrors the M0 DoD: curl -X POST .../bloomery.v1.HealthService/Check -d '{}'.
func TestHealthCheckPlainJSON(t *testing.T) {
	srv := newHealthServer(t, fakePinger{})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		srv.URL+"/bloomery.v1.HealthService/Check", strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, resp.Body.Close()) })
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.JSONEq(t, `{"status":"STATUS_SERVING","version":"v-test"}`, string(body))
}
