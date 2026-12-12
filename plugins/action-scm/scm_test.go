package actionscm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/action"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func TestOpenMergeRequestAndComment(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	bare := filepath.Join(dir, "r.git")
	gitT(t, dir, "init", "--bare", "-b", "main", bare)
	w := filepath.Join(dir, "w")
	gitT(t, dir, "clone", bare, w)
	require.NoError(t, os.WriteFile(filepath.Join(w, "f"), []byte("x"), 0o600))
	gitT(t, w, "add", ".")
	gitT(t, w, "commit", "-m", "init")
	gitT(t, w, "push", "origin", "HEAD:main", "HEAD:refs/heads/bloomery/run-1")
	head := gitT(t, w, "rev-parse", "HEAD")

	open, err := action.Builtins.New(t.Context(), OpenMergeRequest, nil, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, OpenMergeRequest, open.Info().Name)
	repo := scm.RepoRef{Provider: scmlocal.Name, URL: bare}
	req := action.Request{RunID: "r1", NodeKey: "mr", Repo: repo, RunBranch: "bloomery/run-1", DefaultBranch: "main",
		SCM: scmlocal.New(scmlocal.Config{}), IdempotencyKey: "k1", With: map[string]any{"title": "T"}}
	res, err := open.Execute(ctx, req)
	require.NoError(t, err)
	mr := res.Outputs[OutputMergeRequest].(map[string]any)
	require.Equal(t, head, mr["sourceSha"])
	require.Equal(t, "main", mr["targetBranch"])

	again, err := open.Execute(ctx, req)
	require.NoError(t, err)
	require.Equal(t, mr["id"], again.Outputs[OutputMergeRequest].(map[string]any)["id"], "idempotent per key")

	c, err := action.Builtins.New(t.Context(), Comment, nil, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, Comment, c.Info().Name)
	_, err = c.Execute(ctx, action.Request{Repo: repo, SCM: req.SCM, With: map[string]any{"mergeRequest": mr["id"], "body": "hi"}})
	require.NoError(t, err)
	_, err = c.Execute(ctx, action.Request{Repo: repo, SCM: req.SCM, With: map[string]any{"body": "hi"}})
	require.ErrorContains(t, err, "required")

	for _, a := range []action.Action{open, c} {
		_, err = a.Execute(ctx, action.Request{})
		require.ErrorContains(t, err, "no SCM provider")
	}
	req.RunBranch = "missing"
	req.IdempotencyKey = "k2"
	_, err = open.Execute(ctx, req)
	require.Error(t, err)
}
