//go:build integration

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
)

// The runner protocol over HTTP: join token from the CLI, registration
// without a user token, then the runner credential and nothing else.
func TestRunnerRegistrationOverHTTP(t *testing.T) {
	server := startServer(t)
	t.Setenv("BLOOMERY_SERVER", server)
	mustCLI(t, "apply", "-f", "../../examples/getting-started.yaml")

	out := mustCLI(t, "runner-token", "create", "--ttl", "10m")
	token := strings.Fields(out)[0]
	require.True(t, strings.HasPrefix(token, "blj_"), out)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	anon := bloomeryv1connect.NewRunnerServiceClient(http.DefaultClient, server)
	reg, err := anon.Register(t.Context(), connect.NewRequest(&bloomeryv1.RegisterRequest{JoinToken: token, Name: "r1", PublicKey: der,
		Capabilities: &bloomeryv1.RunnerCapabilities{Harnesses: []string{"mock"}, Isolation: "process"}}))
	require.NoError(t, err)

	// A user token is not a runner credential.
	_, err = anon.LeaseTask(t.Context(), connect.NewRequest(&bloomeryv1.LeaseTaskRequest{}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	runner := bloomeryv1connect.NewRunnerServiceClient(http.DefaultClient, server,
		connect.WithInterceptors(bearer(reg.Msg.GetCredential())))
	resp, err := runner.LeaseTask(t.Context(), connect.NewRequest(&bloomeryv1.LeaseTaskRequest{WaitSeconds: 0}))
	require.NoError(t, err)
	require.Nil(t, resp.Msg.GetLease())

	out = mustCLI(t, "runners", "list")
	require.Contains(t, out, reg.Msg.GetRunnerId())
	mustCLI(t, "runners", "revoke", reg.Msg.GetRunnerId())
	_, err = runner.LeaseTask(t.Context(), connect.NewRequest(&bloomeryv1.LeaseTaskRequest{}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	// Join tokens are single use.
	_, err = anon.Register(t.Context(), connect.NewRequest(&bloomeryv1.RegisterRequest{JoinToken: token, Name: "r2", PublicKey: der,
		Capabilities: &bloomeryv1.RunnerCapabilities{Isolation: "process"}}))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}
