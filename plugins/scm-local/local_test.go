package scmlocal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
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

func repo(t *testing.T) (base, rel string) {
	base = t.TempDir()
	gitT(t, base, "init", "--bare", "-b", "main", "r.git")
	work := filepath.Join(base, "w")
	gitT(t, base, "clone", "r.git", work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "f"), []byte("x"), 0o644))
	gitT(t, work, "add", ".")
	gitT(t, work, "commit", "-m", "init")
	gitT(t, work, "push", "origin", "HEAD:main")
	gitT(t, work, "push", "origin", "HEAD:refs/heads/bloomery/run-1")
	return base, "r.git"
}

func TestConcurrentMergeRequests(t *testing.T) {
	base, rel := repo(t)
	p := New(Config{BaseDir: base})
	r := scm.RepoRef{Provider: Name, URL: rel}
	var wg sync.WaitGroup
	ids := make([]string, 10)
	for i := range 10 {
		wg.Go(func() {
			mr, err := p.OpenMergeRequest(t.Context(), scm.MRRequest{
				Repo: r, SourceBranch: "bloomery/run-1", TargetBranch: "main",
				Title: "t", IdempotencyKey: fmt.Sprintf("k%d", i%5),
			})
			require.NoError(t, err)
			ids[i] = mr.ID
		})
	}
	wg.Wait()
	for i := range 5 {
		require.Equal(t, ids[i], ids[i+5], "same key, same merge request")
	}
	all, err := p.ListMergeRequests(t.Context(), r)
	require.NoError(t, err)
	require.Len(t, all, 5)
	for i, mr := range all {
		require.Equal(t, i+1, mr.Number)
	}
	head := gitT(t, filepath.Join(base, rel), "rev-parse", "refs/merge-requests/1/head")
	require.Equal(t, all[0].SourceSHA, head)
}

func TestErrors(t *testing.T) {
	base, rel := repo(t)
	p := New(Config{BaseDir: base})
	ctx := t.Context()
	for _, bad := range []string{"", "-x", "a..b", "a b"} {
		_, err := p.GetBranchHead(ctx, scm.RepoRef{URL: rel}, bad)
		require.ErrorContains(t, err, "invalid branch name", bad)
	}
	_, err := p.GetBranchHead(ctx, scm.RepoRef{URL: "missing.git"}, "main")
	require.ErrorContains(t, err, "repository missing.git")
	plain := filepath.Join(base, "plain")
	require.NoError(t, os.Mkdir(plain, 0o755))
	_, err = p.GetBranchHead(ctx, scm.RepoRef{URL: plain}, "main")
	require.ErrorContains(t, err, "not a git repository")
	_, err = p.GetBranchHead(ctx, scm.RepoRef{URL: ""}, "main")
	require.ErrorContains(t, err, "empty repository url")
	sha, err := p.GetBranchHead(ctx, scm.RepoRef{URL: "file://" + filepath.Join(base, rel)}, "main")
	require.NoError(t, err)
	require.Len(t, sha, 40)
	_, err = p.OpenMergeRequest(ctx, scm.MRRequest{Repo: scm.RepoRef{URL: rel}, SourceBranch: "main", TargetBranch: "main"})
	require.ErrorContains(t, err, "idempotency key")
	_, err = p.VerifyInboundWebhook(nil)
	require.ErrorIs(t, err, scm.ErrNotSupported)
	require.ErrorIs(t, p.CommentMergeRequest(ctx, scm.MRRef{Repo: scm.RepoRef{URL: rel}, ID: "abc"}, "x"), scm.ErrNotFound)
}

// ADR 0060: statuses are recorded per commit, the latest per name.
func TestCommitStatuses(t *testing.T) {
	base, rel := repo(t)
	p := New(Config{BaseDir: base})
	ctx := t.Context()
	r := scm.RepoRef{Provider: Name, URL: rel}
	sha, err := p.GetBranchHead(ctx, r, "main")
	require.NoError(t, err)
	st := scm.CommitStatus{SHA: sha, Ref: "main", Name: "bloomery/evidence", State: scm.StatusFailure, Title: "Run failed",
		ExternalID: "run-1"}
	require.NoError(t, p.SetCommitStatus(ctx, r, st))
	other := st
	other.Name, other.State = "lint", scm.StatusSuccess
	require.NoError(t, p.SetCommitStatus(ctx, r, other))
	st.State, st.Title, st.DetailsURL = scm.StatusSuccess, "Evidence verified", "https://b.example.com/runs/1"
	require.NoError(t, p.SetCommitStatus(ctx, r, st))

	got, err := p.CommitStatuses(ctx, r, sha)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, other, got[0].CommitStatus)
	require.Equal(t, st, got[1].CommitStatus, "the latest status of a name replaces the earlier one")
	none, err := p.CommitStatuses(ctx, r, strings.Repeat("0", 40))
	require.NoError(t, err)
	require.Empty(t, none)

	for _, bad := range []string{strings.Repeat("0", 40), "HEAD", "../../config", sha[:12]} {
		missing := st
		missing.SHA = bad
		require.ErrorIs(t, p.SetCommitStatus(ctx, r, missing), scm.ErrNotFound, bad)
	}
	invalid := st
	invalid.State = "pending"
	require.Error(t, p.SetCommitStatus(ctx, r, invalid))
}
