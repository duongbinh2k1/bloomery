package runner

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/evidence"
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

func TestParseNumstat(t *testing.T) {
	c := parseNumstat("3\t1\tb.go\x00-\t-\tlogo.png\x0010\t0\ta dir/x.go\x00")
	require.Equal(t, &evidence.Changes{Files: []string{"a dir/x.go", "b.go", "logo.png"}, FileCount: 3, Added: 13, Deleted: 1}, c,
		"sorted; binary files count no lines")

	var b strings.Builder
	for i := range evidence.MaxChangedFiles + 5 {
		fmt.Fprintf(&b, "1\t0\tf%05d\x00", i)
	}
	c = parseNumstat(b.String())
	require.Len(t, c.Files, evidence.MaxChangedFiles)
	require.True(t, c.Truncated)
	require.Equal(t, evidence.MaxChangedFiles+5, c.FileCount)
	require.Equal(t, int64(evidence.MaxChangedFiles+5), c.Added, "lines count every file, listed or not")
}
