package scmbitbucket

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/plugins/scm-bitbucket/bitbuckettest"
)

const (
	testRepo   = "acme/app"
	testToken  = "bb-access-token"
	testSecret = "s3cret"
	headMain   = "1111111111111111111111111111111111111111"
	headRun    = "2222222222222222222222222222222222222222"
)

func fakeProvider(t *testing.T, c Config) (*Provider, *bitbuckettest.Server) {
	t.Helper()
	t.Setenv("T_BITBUCKET_TOKEN", testToken)
	t.Setenv("T_BITBUCKET_SECRET", testSecret)
	fake := bitbuckettest.New(testToken)
	t.Cleanup(fake.Close)
	fake.AddRepo(testRepo, map[string]string{"main": headMain, "bloomery/run-1": headRun})
	c.APIURL, c.TokenEnv, c.WebhookSecretEnv = fake.URL+"/", "T_BITBUCKET_TOKEN", "T_BITBUCKET_SECRET"
	p, err := New(t.Context(), c, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func ref() scm.RepoRef {
	return scm.RepoRef{Provider: Name, URL: "https://bitbucket.org/" + testRepo + ".git"}
}

func TestRepoPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://bitbucket.org/acme/app.git":        "acme/app",
		"https://bitbucket.org/acme/app":            "acme/app",
		"https://alice@bitbucket.org/acme/app.git":  "acme/app",
		"git@bitbucket.org:acme/app.git":            "acme/app",
		"ssh://git@bitbucket.org/acme/app.git":      "acme/app",
		"acme/app":                                  "acme/app",
		"https://bitbucket.org/acme/app/":           "acme/app",
		"https://api.bitbucket.org/acme/my-app.git": "acme/my-app",
	} {
		ws, slug, err := RepoPath(in)
		require.NoError(t, err, in)
		require.Equal(t, want, ws+"/"+slug, in)
	}
	for _, bad := range []string{"https://bitbucket.org/app.git", "https://bitbucket.org/a/b/c", "https://bitbucket.org//b"} {
		_, _, err := RepoPath(bad)
		require.Error(t, err, bad)
	}
}

func TestNewChecksConfig(t *testing.T) {
	t.Setenv("T_EMPTY", "")
	_, err := New(t.Context(), Config{APIURL: "ftp://x", TokenEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "http(s)")
	_, err = New(t.Context(), Config{TokenEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "T_EMPTY", "names the variable, not its value")
	t.Setenv("T_SET", "tok")
	_, err = New(t.Context(), Config{TokenEnv: "T_SET", Timeout: "-1s"}, plugin.Host{})
	require.ErrorContains(t, err, "timeout")
	p, err := New(t.Context(), Config{TokenEnv: "T_SET"}, plugin.Host{})
	require.NoError(t, err)
	require.Equal(t, DefaultAPIURL, p.api.String())
}

func TestBranchHeadAndToken(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	head, err := p.GetBranchHead(t.Context(), ref(), "bloomery/run-1")
	require.NoError(t, err)
	require.Equal(t, headRun, head, "a branch with a slash keeps it in the path")
	_, err = p.GetBranchHead(t.Context(), ref(), "nope")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)
	_, err = p.GetBranchHead(t.Context(), scm.RepoRef{URL: fake.URL + "/acme/missing.git"}, "main")
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrBranchNotFound, "a missing repository is not a missing branch")
	require.NotContains(t, err.Error(), testToken, "errors never carry the token")

	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	tok, err := p.IssueToken(t.Context(), ref(), scm.TokenScope{PushPrefix: "bloomery/run-1", TTL: time.Minute})
	require.NoError(t, err)
	require.Equal(t, scm.Token{Value: testToken, ExpiresAt: now.Add(time.Minute), GitUser: "x-token-auth"}, tok,
		"Bitbucket takes access tokens over HTTPS as user x-token-auth")
	require.NoError(t, p.RevokeToken(t.Context(), ref(), ""), "the configured token has no ID: nothing to revoke")
	_, err = p.IssueToken(t.Context(), scm.RepoRef{URL: "https://bitbucket.org/app.git"}, scm.TokenScope{})
	require.Error(t, err)
}

func TestPullRequestsAndComments(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	req := scm.MRRequest{Repo: ref(), SourceBranch: "bloomery/run-1", TargetBranch: "main", Title: "T", Description: "D\n",
		IdempotencyKey: "k1"}
	mr, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, scm.MR{ID: "1", URL: fake.URL + "/pull-requests/1", SourceSHA: headRun}, mr,
		"the full head, not the short hash Bitbucket shows")
	again, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, mr, again)
	other := req
	other.IdempotencyKey = "k2"
	mr2, err := p.OpenMergeRequest(t.Context(), other)
	require.NoError(t, err)
	require.Equal(t, "2", mr2.ID, "another key is another pull request")
	missing := req
	missing.SourceBranch = "nope"
	_, err = p.OpenMergeRequest(t.Context(), missing)
	require.ErrorIs(t, err, scm.ErrBranchNotFound)

	require.NoError(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: ref(), ID: "1"}, "verified ✓"))
	got := fake.Repo(testRepo).PullRequests
	require.Equal(t, []string{"verified ✓"}, got[0].Comments)
	require.Equal(t, "D\n\n<!-- bloomery-idempotency-key: k1 -->", got[0].Description)
	require.Equal(t, "main", got[0].Destination)
	require.ErrorIs(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: ref(), ID: "../x"}, "x"), scm.ErrNotFound)
	require.ErrorIs(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: ref(), ID: "9"}, "x"), scm.ErrNotFound)

	require.ErrorIs(t, p.CommentIssue(t.Context(), ref(), "1", "x"), scm.ErrNotSupported, "Bitbucket removed issues")
}

// A branch name with a quote stays one literal of the filter.
func TestFindOpenQuotesBranches(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	fake.AddRepo("acme/q", map[string]string{`we"ird\b`: headRun, "main": headMain})
	r := scm.RepoRef{URL: "https://bitbucket.org/acme/q.git"}
	req := scm.MRRequest{Repo: r, SourceBranch: `we"ird\b`, TargetBranch: "main", Title: "T", IdempotencyKey: "k"}
	mr, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	again, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, mr.ID, again.ID)
	require.Len(t, fake.Repo("acme/q").PullRequests, 1)
}

// ADR 0060: a build status keyed by the name, overwritten on a repeat; the
// summary does not fit and is not sent.
func TestSetCommitStatus(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	st := scm.CommitStatus{SHA: headRun, Ref: "bloomery/run-1", Name: scm.EvidenceStatusName, State: scm.StatusFailure,
		Title: "Run failed", Summary: "**long**", DetailsURL: "https://b.example.com/runs/r1?tab=evidence", ExternalID: "r1"}
	require.NoError(t, p.SetCommitStatus(t.Context(), ref(), st))
	require.Equal(t, []bitbuckettest.Status{{Commit: headRun, Key: scm.EvidenceStatusName, Name: scm.EvidenceStatusName, State: "FAILED",
		Description: "Run failed", URL: "https://b.example.com/runs/r1?tab=evidence", Refname: "bloomery/run-1"}},
		fake.Repo(testRepo).Statuses)
	st.State, st.Title, st.Ref, st.DetailsURL = scm.StatusSuccess, "Evidence verified", "", ""
	require.NoError(t, p.SetCommitStatus(t.Context(), ref(), st))
	require.Equal(t, []bitbuckettest.Status{{Commit: headRun, Key: scm.EvidenceStatusName, Name: scm.EvidenceStatusName,
		State: "SUCCESSFUL", Description: "Evidence verified"}}, fake.Repo(testRepo).Statuses, "the same key is replaced")
	bad := st
	bad.State = "pending"
	require.Error(t, p.SetCommitStatus(t.Context(), ref(), bad))
	bad = st
	bad.DetailsURL = "javascript:alert(1)"
	require.ErrorContains(t, p.SetCommitStatus(t.Context(), ref(), bad), "details URL", "validated before it is sent")
	bad = st
	bad.Title = strings.Repeat("x", scm.MaxStatusTitle+1)
	require.Error(t, p.SetCommitStatus(t.Context(), ref(), bad))
	require.Len(t, fake.Repo(testRepo).Statuses, 1, "nothing invalid reached Bitbucket")
	require.Equal(t, "Evidence verified", fake.Repo(testRepo).Statuses[0].Description)
	st.SHA = strings.Repeat("0", 40)
	require.ErrorIs(t, p.SetCommitStatus(t.Context(), ref(), st), scm.ErrNotFound)
}

// TestRealBitbucket runs read-only calls against Bitbucket Cloud when
// BITBUCKET_TOKEN and BITBUCKET_TEST_REPO (workspace/slug) are set.
func TestRealBitbucket(t *testing.T) {
	repo := os.Getenv("BITBUCKET_TEST_REPO")
	if os.Getenv("BITBUCKET_TOKEN") == "" || repo == "" {
		t.Skip("set BITBUCKET_TOKEN and BITBUCKET_TEST_REPO to run against Bitbucket Cloud")
	}
	p, err := New(t.Context(), Config{}, plugin.Host{})
	require.NoError(t, err)
	r := scm.RepoRef{Provider: Name, URL: "https://bitbucket.org/" + repo + ".git"}
	branch := os.Getenv("BITBUCKET_TEST_BRANCH")
	if branch == "" {
		branch = "main"
	}
	head, err := p.GetBranchHead(t.Context(), r, branch)
	require.NoError(t, err)
	require.Len(t, head, 40)
	_, err = p.GetBranchHead(t.Context(), r, "bloomery-no-such-branch")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)
}
