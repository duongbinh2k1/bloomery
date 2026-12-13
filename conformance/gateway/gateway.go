// Package gateway is the conformance suite for gateway.Gateway (DESIGN §23.4).
package gateway

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// Spender records spend on an issued key, as model calls through the
// gateway would. Nil for gateways that issue no keys.
type Spender func(key gateway.Key, usd float64)

// ConformanceModel is the model Run issues a key for.
const ConformanceModel = "claude-sonnet-4-5"

// Run checks g against the gateway contract. providers are those g routes
// ConformanceModel to (ADR 0049); nil for a gateway that cannot tell.
func Run(t *testing.T, g gateway.Gateway, spend Spender, providers []string) {
	t.Helper()
	ctx := t.Context()
	info := g.Info()
	require.NotEmpty(t, info.Name)
	require.GreaterOrEqual(t, info.UsageDelay, time.Duration(0))

	k, err := g.IssueKey(ctx, gateway.KeyRequest{TaskID: "t1", RunID: "r1", MaxBudgetUSD: 1.5,
		Models: []string{ConformanceModel}, TTL: time.Hour})
	require.NoError(t, err)
	if k.ID == "" {
		require.Empty(t, k.Value, "a key without an id has no secret either")
		require.False(t, info.AuthoritativeUsage, "a gateway that issues no keys cannot report usage")
		require.Zero(t, info.UsageDelay, "nothing to settle without keys")
		require.NoError(t, g.RevokeKey(ctx, "anything"))
		return
	}
	require.Equal(t, providers, k.Providers, "the providers of the key's model, sorted")
	require.NotEmpty(t, k.Value)
	require.NotEqual(t, k.ID, k.Value, "the id is safe to store, so it must not be the secret")
	require.NotEmpty(t, k.BaseURL)
	require.True(t, k.ExpiresAt.After(time.Now()), "the key expires in the future")

	u, err := g.Usage(ctx, k.ID)
	require.NoError(t, err)
	require.Zero(t, u.SpendUSD, "a fresh key has spent nothing")
	if spend != nil {
		spend(k, 0.25)
		u, err = g.Usage(ctx, k.ID)
		require.NoError(t, err)
		require.InDelta(t, 0.25, u.SpendUSD, 1e-9)
	}

	k2, err := g.IssueKey(ctx, gateway.KeyRequest{TaskID: "t1", RunID: "r1", TTL: time.Hour})
	require.NoError(t, err)
	require.NotEqual(t, k.ID, k2.ID, "every lease gets its own key")
	require.Empty(t, k2.Providers, "a key for any model names no provider")

	require.NoError(t, g.RevokeKey(ctx, k.ID))
	require.NoError(t, g.RevokeKey(ctx, k.ID), "revoking twice succeeds")
	u, err = g.Usage(ctx, k.ID)
	require.NoError(t, err, "a revoked key's usage stays readable (ADR 0066)")
	if spend != nil {
		require.InDelta(t, 0.25, u.SpendUSD, 1e-9, "revoking keeps what the key spent")
	}
	require.NoError(t, g.RevokeKey(ctx, k2.ID))
	_, err = g.Usage(ctx, "never-issued")
	require.True(t, errors.Is(err, gateway.ErrUnknownKey), "a key never issued is unknown: %v", err)
}
