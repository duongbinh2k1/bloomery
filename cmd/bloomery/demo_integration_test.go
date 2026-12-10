//go:build integration

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// M3 DoD 1: `bloomery demo` finishes in under 60s, the run succeeds, the run
// branch has the agent's commit and a local merge request exists.
func TestDemo(t *testing.T) {
	var out bytes.Buffer
	dir := t.TempDir()
	res, err := runDemo(t.Context(), dir, &out, slog.New(slog.DiscardHandler))
	require.NoError(t, err, out.String())
	require.Equal(t, "succeeded", res.Status, out.String())
	require.Less(t, res.Elapsed, 60*time.Second)

	msg := gitE(t, res.Repo, "log", "-1", "--format=%B", res.Branch)
	require.Contains(t, msg, "Bloomery-Node: implement")
	require.Len(t, taskCommits(t, res.Repo, res.Branch), 1, "one agent commit; the script changed nothing tracked")
	require.Contains(t, gitE(t, res.Repo, "show", res.Branch+":greet/__init__.py"), "def farewell")

	require.NotNil(t, res.MergeRequest)
	require.Equal(t, res.Branch, res.MergeRequest.SourceBranch)
	require.Equal(t, "main", res.MergeRequest.TargetBranch)
	require.Equal(t, res.Commit, res.MergeRequest.SourceSHA)
	require.True(t, strings.Contains(out.String(), "approved by bob"), out.String())
}
