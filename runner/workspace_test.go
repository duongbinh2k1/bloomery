package runner

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
)

func TestGitTokenAuth(t *testing.T) {
	g := newGit("a", "a@x", "glpat-x")
	require.Contains(t, g.env, "GIT_CONFIG_VALUE_0=Authorization: Basic "+base64.StdEncoding.EncodeToString([]byte("oauth2:glpat-x")))
	require.NotContains(t, strings.Join(newGit("a", "a@x", "").env, " "), "Authorization", "no token, no header")
}

func TestRetryTransient(t *testing.T) {
	calls := 0
	err := retryTransient(t.Context(), slog.New(slog.DiscardHandler), "x", func() error {
		calls++
		if calls < 3 {
			return connect.NewError(connect.CodeUnavailable, errors.New("server restarting"))
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 3, calls, "unavailable is retried")

	calls = 0
	err = retryTransient(t.Context(), slog.New(slog.DiscardHandler), "x", func() error {
		calls++
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("lease lost"))
	})
	require.Error(t, err)
	require.Equal(t, 1, calls, "a lost lease is not retried")
}
