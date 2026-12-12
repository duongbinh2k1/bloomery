package api

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/runnerapi"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// ADR 0061: the lease names the user git sends the SCM token under, so a
// Bitbucket access token reaches git as x-token-auth.
func TestLeaseCredentials(t *testing.T) {
	exp := time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		lease runnerapi.Lease
		want  *bloomeryv1.Credentials
	}{
		"provider's user": {
			lease: runnerapi.Lease{SCMToken: scm.Token{Value: "bb", ExpiresAt: exp, GitUser: "x-token-auth"}},
			want:  &bloomeryv1.Credentials{ScmToken: "bb", ScmTokenUser: "x-token-auth", ScmTokenExpiresAt: timestamppb.New(exp)},
		},
		"default user": {
			lease: runnerapi.Lease{SCMToken: scm.Token{Value: "glpat"}},
			want:  &bloomeryv1.Credentials{ScmToken: "glpat", ScmTokenUser: scm.DefaultGitUser},
		},
		"no token, no user": {
			lease: runnerapi.Lease{GatewayKey: gateway.Key{Value: "k", BaseURL: "https://gw", ExpiresAt: exp}},
			want:  &bloomeryv1.Credentials{GatewayUrl: "https://gw", GatewayKey: "k", GatewayKeyExpiresAt: timestamppb.New(exp)},
		},
	} {
		got := leaseCredentials(&tc.lease)
		require.True(t, proto.Equal(tc.want, got), "%s: got %v", name, got)
	}
}
