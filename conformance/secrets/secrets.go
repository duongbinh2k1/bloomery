// Package secrets is the conformance suite for secrets.Store (ADR 0038,
// DESIGN §23.4).
package secrets

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/secrets"
)

// Fixture is a store prepared for the suite.
type Fixture struct {
	// Single holds exactly one value, "single-value".
	Single string
	// Multi holds the fields user = "bloomery" and password = "p1".
	Multi string
	// Missing does not exist.
	Missing string
	// Rotate sets Multi's password to value, as an operator would.
	Rotate func(t *testing.T, value string)
}

// Run checks s against the store contract.
func Run(t *testing.T, s secrets.Store, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, s.Info().Name)

	got, err := s.Get(ctx, fx.Single, "")
	require.NoError(t, err)
	require.Equal(t, "single-value", got.Value)

	got, err = s.Get(ctx, fx.Multi, "password")
	require.NoError(t, err)
	require.Equal(t, "p1", got.Value)
	user, err := s.Get(ctx, fx.Multi, "user")
	require.NoError(t, err)
	require.Equal(t, "bloomery", user.Value)
	_, err = s.Get(ctx, fx.Multi, "no-such-key")
	require.ErrorIs(t, err, secrets.ErrNotFound)
	_, err = s.Get(ctx, fx.Missing, "")
	require.ErrorIs(t, err, secrets.ErrNotFound)

	fx.Rotate(t, "p2")
	rotated, err := s.Get(ctx, fx.Multi, "password")
	require.NoError(t, err)
	require.Equal(t, "p2", rotated.Value, "a rotation is visible on the next read")
	if got.Version != "" {
		require.NotEqual(t, got.Version, rotated.Version, "a store with versions reports a new one")
	}
}
