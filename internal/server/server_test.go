package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
)

type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

func startServer(t *testing.T) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	srv, err := Listen(ctx, "127.0.0.1:0", Deps{DB: okPinger{}, Version: "v-test", Log: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	return "http://" + srv.Addr().String(), cancel, done
}

func TestServerServesHealthAndShutsDown(t *testing.T) {
	url, cancel, done := startServer(t)

	client := bloomeryv1connect.NewHealthServiceClient(http.DefaultClient, url)
	resp, err := client.Check(t.Context(), connect.NewRequest(&bloomeryv1.CheckRequest{}))
	require.NoError(t, err)
	require.Equal(t, bloomeryv1.CheckResponse_STATUS_SERVING, resp.Msg.GetStatus())

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
}

// gRPC clients need HTTP/2 without TLS (h2c) against a plain listener.
func TestServerSpeaksGRPCOverH2C(t *testing.T) {
	url, cancel, _ := startServer(t)
	defer cancel()

	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true) // h2c only: fails if the server falls back to HTTP/1.1
	h2c := &http.Client{Transport: &http.Transport{Protocols: protocols}}
	client := bloomeryv1connect.NewHealthServiceClient(h2c, url, connect.WithGRPC())
	resp, err := client.Check(t.Context(), connect.NewRequest(&bloomeryv1.CheckRequest{}))
	require.NoError(t, err)
	require.Equal(t, bloomeryv1.CheckResponse_STATUS_SERVING, resp.Msg.GetStatus())
}

func TestListenFailsOnBusyAddress(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	_, err = Listen(t.Context(), ln.Addr().String(), Deps{DB: okPinger{}, Log: slog.New(slog.DiscardHandler)})
	require.ErrorContains(t, err, "listen on")
}
