package scmgithub

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/plugins/scm-github/githubtest"
)

const (
	testRepo   = "acme/app"
	testSecret = "s3cret"
	testApp    = 4242
)

func tokenProvider(t *testing.T) (*Provider, *githubtest.Server) {
	t.Helper()
	t.Setenv("T_GITHUB_TOKEN", "ghp_test")
	t.Setenv("T_GITHUB_SECRET", testSecret)
	fake := githubtest.New("ghp_test")
	t.Cleanup(fake.Close)
	fake.AddRepo(testRepo, map[string]string{"main": "m1", "bloomery/run-1": "f1"})
	p, err := New(t.Context(), Config{APIURL: fake.URL + "/", TokenEnv: "T_GITHUB_TOKEN", WebhookSecretEnv: "T_GITHUB_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func appProvider(t *testing.T) (*Provider, *githubtest.Server) {
	t.Helper()
	key, pub := githubtest.AppKey()
	t.Setenv("T_GITHUB_APP_KEY", key)
	t.Setenv("GITHUB_WEBHOOK_SECRET", testSecret)
	fake := githubtest.New("") // no static token: everything goes through the App
	t.Cleanup(fake.Close)
	fake.EnableApp(testApp, pub)
	fake.AddRepo(testRepo, map[string]string{"main": "m1", "bloomery/run-1": "f1"})
	fake.AddRepo("acme/other", map[string]string{"main": "o1"})
	fake.Install(testRepo, 7)
	fake.Install("acme/other", 7)
	p, err := New(t.Context(), Config{APIURL: fake.URL, AppID: testApp, PrivateKeyEnv: "T_GITHUB_APP_KEY"}, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func ref(fake *githubtest.Server) scm.RepoRef {
	return scm.RepoRef{Provider: Name, URL: fake.URL + "/" + testRepo + ".git"}
}

func TestRepoPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/app.git":   "acme/app",
		"https://github.com/acme/app":       "acme/app",
		"git@github.com:acme/app.git":       "acme/app",
		"ssh://git@github.com/acme/app.git": "acme/app",
		"https://ghe.example.com/acme/app/": "acme/app",
		"acme/app":                          "acme/app",
	} {
		owner, name, err := RepoPath(in)
		require.NoError(t, err, in)
		require.Equal(t, want, owner+"/"+name, in)
	}
	for _, bad := range []string{"https://github.com/app.git", "https://github.com/a/b/c", "https://github.com//b"} {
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
	_, err = New(t.Context(), Config{AppID: 1, PrivateKeyEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "T_EMPTY")
	_, err = New(t.Context(), Config{AppID: 1, PrivateKeyEnv: "T_SET"}, plugin.Host{})
	require.ErrorContains(t, err, "not PEM")
	_, err = New(t.Context(), Config{AppID: -1, PrivateKeyEnv: "T_SET"}, plugin.Host{})
	require.ErrorContains(t, err, "appId")

	key, _ := githubtest.AppKey()
	t.Setenv("T_ONE_LINE_KEY", strings.ReplaceAll(key, "\n", `\n`))
	_, err = New(t.Context(), Config{AppID: 1, PrivateKeyEnv: "T_ONE_LINE_KEY"}, plugin.Host{})
	require.NoError(t, err, "a key pasted on one line with literal \\n is accepted")
}

func TestBranchHead(t *testing.T) {
	p, fake := tokenProvider(t)
	head, err := p.GetBranchHead(t.Context(), ref(fake), "bloomery/run-1")
	require.NoError(t, err)
	require.Equal(t, "f1", head, "slashes in branch names stay path separators")
	_, err = p.GetBranchHead(t.Context(), ref(fake), "nope")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)

	_, err = p.GetBranchHead(t.Context(), scm.RepoRef{URL: "https://github.com/acme/missing"}, "main")
	require.Error(t, err)
	_, err = p.GetBranchHead(t.Context(), scm.RepoRef{URL: fake.URL + "/acme/missing"}, "main")
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrBranchNotFound, "a missing repository is not a missing branch")
	require.NotContains(t, err.Error(), "ghp_test", "errors never carry the token")
}

func TestPullRequestsAndComments(t *testing.T) {
	p, fake := tokenProvider(t)
	req := scm.MRRequest{Repo: ref(fake), SourceBranch: "bloomery/run-1", TargetBranch: "main", Title: "T", Description: "D\n", IdempotencyKey: "k1"}
	mr, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, scm.MR{ID: "1", URL: fake.URL + "/acme/app/pull/1", SourceSHA: "f1"}, mr)
	again, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, mr, again, "the same key finds the open pull request")
	other := req
	other.IdempotencyKey = "k2"
	_, err = p.OpenMergeRequest(t.Context(), other)
	require.ErrorContains(t, err, "already exists", "GitHub allows one open pull request per head and base")

	require.NoError(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: ref(fake), ID: "1"}, "verified ✓"))
	pulls := fake.Repo(testRepo).Pulls
	require.Equal(t, []string{"verified ✓"}, pulls[0].Comments)
	require.Equal(t, "D\n\n<!-- bloomery-idempotency-key: k1 -->", pulls[0].Body)
	for _, id := range []string{"../x", "0", "9"} {
		require.ErrorIs(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: ref(fake), ID: id}, "x"), scm.ErrNotFound, id)
	}
}

func TestTokenModeHandsOutTheToken(t *testing.T) {
	p, fake := tokenProvider(t)
	tok, err := p.IssueToken(t.Context(), ref(fake), scm.TokenScope{PushPrefix: "bloomery/run-1", TTL: time.Minute})
	require.NoError(t, err)
	require.Equal(t, "ghp_test", tok.Value)
	require.Empty(t, tok.ID, "the configured token is not revoked")
	require.NoError(t, p.RevokeToken(t.Context(), ref(fake), tok.ID))
	require.Empty(t, fake.Grants())
}

// branchStatus reads a branch with token and returns the HTTP status.
func branchStatus(t *testing.T, fake *githubtest.Server, token string) int {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.URL+"/repos/acme/app/branches/main", nil)
	require.NoError(t, err)
	r.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(r)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// ADR 0070: an installation token handed to a runner is revoked with the
// token itself, which only the instance that minted it holds.
func TestAppModeRevokesPushTokens(t *testing.T) {
	p, fake := appProvider(t)
	ctx := t.Context()
	push, err := p.IssueToken(ctx, ref(fake), scm.TokenScope{PushPrefix: "bloomery/run-1"})
	require.NoError(t, err)
	other, err := p.IssueToken(ctx, ref(fake), scm.TokenScope{PushPrefix: "bloomery/run-2"})
	require.NoError(t, err)
	require.NotEmpty(t, push.ID)
	require.NotContains(t, push.ID, push.Value, "the id is not the secret")
	require.NotEqual(t, push.ID, other.ID)
	require.Equal(t, http.StatusOK, branchStatus(t, fake, push.Value))

	fake.FailRevokes = 1
	require.ErrorContains(t, p.RevokeToken(ctx, ref(fake), push.ID), "HTTP 500")
	require.Equal(t, http.StatusOK, branchStatus(t, fake, push.Value), "a failed revoke leaves the token to a retry")

	require.NoError(t, p.RevokeToken(ctx, ref(fake), push.ID))
	require.Equal(t, http.StatusUnauthorized, branchStatus(t, fake, push.Value), "a revoked token no longer works")
	require.Equal(t, http.StatusOK, branchStatus(t, fake, other.Value), "only that token is revoked")
	require.NoError(t, p.RevokeToken(ctx, ref(fake), push.ID), "revoking again succeeds")

	// Another replica, or this one after a restart, does not hold the token.
	replica, err := New(ctx, Config{APIURL: fake.URL, AppID: testApp, PrivateKeyEnv: "T_GITHUB_APP_KEY"}, plugin.Host{})
	require.NoError(t, err)
	require.ErrorIs(t, replica.RevokeToken(ctx, ref(fake), other.ID), scm.ErrTokenNotHeld)
	require.Equal(t, http.StatusOK, branchStatus(t, fake, other.Value))
	expired := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10) + "-00"
	require.NoError(t, replica.RevokeToken(ctx, ref(fake), expired), "an expired token counts as revoked")
	require.Error(t, replica.RevokeToken(ctx, ref(fake), "ghs_value"), "not an id this provider issues")

	// GitHub refuses a token revoked elsewhere (or expired) with 401.
	fakeRevoke(t, fake, other.Value)
	require.NoError(t, p.RevokeToken(ctx, ref(fake), other.ID), "a token GitHub refuses counts as revoked")
}

// fakeRevoke revokes a token at the fake directly, as an admin would.
func fakeRevoke(t *testing.T, fake *githubtest.Server, token string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, fake.URL+"/installation/token", nil)
	require.NoError(t, err)
	r.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(r)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func TestAppModeTokens(t *testing.T) {
	p, fake := appProvider(t)
	ctx := t.Context()
	_, err := p.OpenMergeRequest(ctx, scm.MRRequest{Repo: ref(fake), SourceBranch: "bloomery/run-1", TargetBranch: "main",
		Title: "T", IdempotencyKey: "k"})
	require.NoError(t, err)
	_, err = p.GetBranchHead(ctx, ref(fake), "main")
	require.NoError(t, err)
	grants := fake.Grants()
	require.Len(t, grants, 1, "the provider's API token is cached")
	require.Equal(t, []string{testRepo}, grants[0].Repositories, "limited to the repository even though the App has more")
	require.Equal(t, map[string]string{"contents": "read", "pull_requests": "write", "issues": "write", "actions": "read",
		"checks": "write"}, grants[0].Permissions)

	push, err := p.IssueToken(ctx, ref(fake), scm.TokenScope{PushPrefix: "bloomery/run-1"})
	require.NoError(t, err)
	again, err := p.IssueToken(ctx, ref(fake), scm.TokenScope{PushPrefix: "bloomery/run-2"})
	require.NoError(t, err)
	require.NotEqual(t, push.Value, again.Value, "a fresh token per lease")
	require.WithinDuration(t, time.Now().Add(time.Hour), push.ExpiresAt, time.Minute)
	grants = fake.Grants()
	require.Len(t, grants, 3)
	require.Equal(t, map[string]string{"contents": "write"}, grants[1].Permissions, "a runner can push, nothing else")

	// The runner's token cannot open pull requests.
	key := push.Value
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, fake.URL+"/repos/acme/app/pulls",
		strings.NewReader(`{"title":"x","head":"bloomery/run-1","base":"main"}`))
	require.NoError(t, err)
	r.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(r)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	fake.AddRepo("acme/uninstalled", map[string]string{"main": "u1"})
	_, err = p.IssueToken(ctx, scm.RepoRef{URL: fake.URL + "/acme/uninstalled"}, scm.TokenScope{})
	require.ErrorIs(t, err, scm.ErrNotFound)
	require.ErrorContains(t, err, "not installed")
}

func TestAppTokenIsRenewedBeforeExpiry(t *testing.T) {
	p, fake := appProvider(t)
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	p.creds.(*appAuth).now = clock
	fake.SetClock(clock)
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }

	_, err := p.GetBranchHead(t.Context(), ref(fake), "main")
	require.NoError(t, err)
	advance(50 * time.Minute)
	_, err = p.GetBranchHead(t.Context(), ref(fake), "main")
	require.NoError(t, err)
	require.Len(t, fake.Grants(), 1, "still valid: reused")
	advance(6 * time.Minute) // within five minutes of the one-hour expiry
	_, err = p.GetBranchHead(t.Context(), ref(fake), "main")
	require.NoError(t, err)
	require.Len(t, fake.Grants(), 2, "renewed before it expires")
}

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyInboundWebhook(t *testing.T) {
	p, _ := tokenProvider(t)
	p.ciApp = "circleci-checks" // check suites decide alone for CI apps other than GitHub Actions
	hook := func(sig, event, body string) (scm.InboundEvent, error) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/github/x", strings.NewReader(body))
		r.Header.Set("X-Hub-Signature-256", sig)
		r.Header.Set("X-GitHub-Event", event)
		r.Header.Set("X-GitHub-Delivery", "d-1")
		return p.VerifyInboundWebhook(r)
	}
	suite := func(app, conclusion string) string {
		return `{"action":"completed","check_suite":{"id":42,"head_branch":"bloomery/run-1","head_sha":"abc","conclusion":"` +
			conclusion + `","app":{"slug":"` + app + `"}}}`
	}
	body := suite("circleci-checks", "success")
	ev, err := hook(sign(body), "check_suite", body)
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "bloomery/run-1", DeliveryID: "d-1",
		Payload: map[string]any{"ref": "bloomery/run-1", "sha": "abc", "pipelineId": int64(42), "status": "success"}}, ev,
		"the same payload keys as GitLab")
	for _, c := range []string{"failure", "timed_out", "cancelled", "action_required"} {
		body := suite("circleci-checks", c)
		ev, err := hook(sign(body), "check_suite", body)
		require.NoError(t, err, c)
		require.Equal(t, scm.SignalPipelineFailed, ev.Signal, c)
	}
	for name, body := range map[string]string{
		"neutral":                 suite("circleci-checks", "neutral"),
		"other app":               suite("dependabot", "success"),
		"requested":               `{"action":"requested","check_suite":{"conclusion":"success","app":{"slug":"circleci-checks"}}}`,
		"workflow run of Actions": `{"action":"completed","workflow_run":{"id":1,"head_sha":"abc","conclusion":"success"}}`,
		"open PR":                 `{"action":"opened","pull_request":{"number":3}}`,
		"closed":                  `{"action":"closed","pull_request":{"number":3,"merged":false}}`,
	} {
		event := "check_suite"
		if strings.Contains(body, "pull_request") {
			event = "pull_request"
		}
		if strings.Contains(body, "workflow_run") {
			event = "workflow_run"
		}
		_, err := hook(sign(body), event, body)
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, name)
	}

	merged := `{"action":"closed","pull_request":{"number":3,"merged":true,"merge_commit_sha":"m1","head":{"ref":"bloomery/run-1"}}}`
	ev, err = hook(sign(merged), "pull_request", merged)
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: "bloomery/run-1", MergedMR: "3", DeliveryID: "d-1",
		Payload: map[string]any{"mergeRequest": "3", "sha": "m1"}}, ev)

	_, err = hook(sign(`{}`), "ping", `{}`)
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	_, err = hook(sign(body), "check_suite", body+" ")
	require.ErrorContains(t, err, "does not match", "the signature covers the exact body")
	for _, sig := range []string{"", "sha1=00", "sha256=zz"} {
		_, err = hook(sig, "check_suite", body)
		require.Error(t, err, sig)
		require.NotErrorIs(t, err, scm.ErrIgnoredEvent, sig)
	}
	_, err = hook(sign(`{`), "check_suite", `{`)
	require.Error(t, err)

	t.Setenv("T_NO_SECRET", "")
	q, err := New(t.Context(), Config{TokenEnv: "T_GITHUB_TOKEN", WebhookSecretEnv: "T_NO_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	_, err = q.VerifyInboundWebhook(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
	require.ErrorIs(t, err, scm.ErrNotSupported, "no secret configured: no webhooks")
}

func TestIssueEvents(t *testing.T) {
	p, _ := tokenProvider(t)
	hook := func(event, body string) (scm.InboundEvent, error) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/github/x", strings.NewReader(body))
		r.Header.Set("X-Hub-Signature-256", sign(body))
		r.Header.Set("X-GitHub-Event", event)
		r.Header.Set("X-GitHub-Delivery", "d-9")
		return p.VerifyInboundWebhook(r)
	}
	const issue = `"issue":{"number":12,"title":"Add search","body":"As a user…","html_url":"https://github.com/acme/app/issues/12",` +
		`"user":{"login":"carol","type":"User"},"labels":[{"name":"bug"},{"name":"bloomery"}]}`
	ev, err := hook("issues", `{"action":"labeled","label":{"name":"bloomery"},`+issue+`,"sender":{"login":"alice","type":"User"}}`)
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{DeliveryID: "d-9", Issue: &scm.IssueEvent{Kind: scm.IssueLabeled, Sender: "alice", Number: "12",
		Title: "Add search", Body: "As a user…", URL: "https://github.com/acme/app/issues/12", Author: "carol",
		Labels: []string{"bug", "bloomery"}, AddedLabels: []string{"bloomery"}}}, ev)

	ev, err = hook("issue_comment", `{"action":"created","comment":{"body":"/bloomery run feature"},`+issue+
		`,"sender":{"login":"bloomery[bot]","type":"Bot"}}`)
	require.NoError(t, err)
	require.Equal(t, scm.IssueCommented, ev.Issue.Kind)
	require.Equal(t, "/bloomery run feature", ev.Issue.Comment)
	require.True(t, ev.Issue.SenderIsBot, "the core ignores bots, including its own replies")
	require.Empty(t, ev.Signal)

	for name, c := range map[string]struct{ event, body string }{
		"unlabeled":      {"issues", `{"action":"unlabeled","label":{"name":"bloomery"},` + issue + `,"sender":{"login":"a"}}`},
		"opened":         {"issues", `{"action":"opened",` + issue + `,"sender":{"login":"a"}}`},
		"edited comment": {"issue_comment", `{"action":"edited","comment":{"body":"/bloomery run x"},` + issue + `,"sender":{"login":"a"}}`},
		"no issue":       {"issue_comment", `{"action":"created","comment":{"body":"x"},"sender":{"login":"a"}}`},
	} {
		_, err := hook(c.event, c.body)
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, name)
	}
}

// TestRealGitHub runs read-only calls against GitHub when GITHUB_TOKEN
// and GITHUB_TEST_REPO (owner/name) are set; GITHUB_API_URL selects
// GitHub Enterprise Server.
func TestRealGitHub(t *testing.T) {
	repo := os.Getenv("GITHUB_TEST_REPO")
	if os.Getenv("GITHUB_TOKEN") == "" || repo == "" {
		t.Skip("set GITHUB_TOKEN and GITHUB_TEST_REPO to run against a real GitHub")
	}
	p, err := New(t.Context(), Config{APIURL: os.Getenv("GITHUB_API_URL")}, plugin.Host{})
	require.NoError(t, err)
	r := scm.RepoRef{Provider: Name, URL: "https://github.com/" + repo + ".git"}
	branch := os.Getenv("GITHUB_TEST_BRANCH")
	if branch == "" {
		branch = "main"
	}
	head, err := p.GetBranchHead(t.Context(), r, branch)
	require.NoError(t, err)
	require.Len(t, head, 40)
	_, err = p.GetBranchHead(t.Context(), r, "bloomery-no-such-branch")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)
}

// ADR 0035: with GitHub Actions, the commit's workflow runs decide CI
// together.
func TestWorkflowRunEvents(t *testing.T) {
	p, fake := tokenProvider(t)
	hook := func(event, body string) (scm.InboundEvent, error) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/github/x", strings.NewReader(body))
		r.Header.Set("X-Hub-Signature-256", sign(body))
		r.Header.Set("X-GitHub-Event", event)
		r.Header.Set("X-GitHub-Delivery", "d-7")
		return p.VerifyInboundWebhook(r)
	}
	set := func(id int64, name, status, conclusion string) {
		fake.SetWorkflowRun(testRepo, githubtest.WorkflowRun{ID: id, Name: name, HeadSHA: "abc", HeadBranch: "bloomery/run-1",
			Status: status, Conclusion: conclusion})
	}
	done := func(id int64, name, conclusion string) string {
		return fmt.Sprintf(`{"action":"completed","workflow_run":{"id":%d,"name":%q,"head_branch":"bloomery/run-1","head_sha":"abc",`+
			`"status":"completed","conclusion":%q,"html_url":"https://github.com/acme/app/actions/runs/%d"},"repository":{"full_name":%q}}`,
			id, name, conclusion, id, testRepo)
	}
	set(1, "test", "completed", "success")
	set(2, "lint", "in_progress", "")
	set(3, "other-commit", "in_progress", "")
	fake.SetWorkflowRun(testRepo, githubtest.WorkflowRun{ID: 3, Name: "test", HeadSHA: "old", Status: "in_progress"})

	_, err := hook("workflow_run", done(1, "test", "success"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "lint is still running on the commit")

	set(2, "lint", "completed", "skipped")
	ev, err := hook("workflow_run", done(2, "lint", "skipped"))
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "bloomery/run-1", DeliveryID: "d-7",
		Payload: map[string]any{"ref": "bloomery/run-1", "sha": "abc", "pipelineId": int64(2), "status": "skipped",
			"name": "lint", "url": "https://github.com/acme/app/actions/runs/2"}}, ev,
		"every run on the commit has passed; runs on other commits do not count")

	set(4, "deploy-preview", "completed", "failure")
	ev, err = hook("workflow_run", done(4, "deploy-preview", "failure"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineFailed, ev.Signal, "a failed run fails the commit at once")
	require.Equal(t, "deploy-preview", ev.Payload["name"])
	_, err = hook("workflow_run", done(1, "test", "success"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "a failure on the commit was already reported")

	p.ciWorkflows = []string{"test", "lint"}
	ev, err = hook("workflow_run", done(1, "test", "success"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal, "ciWorkflows: deploy-preview does not count")
	_, err = hook("workflow_run", done(4, "deploy-preview", "failure"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)

	for name, body := range map[string]string{
		"requested":   `{"action":"requested","workflow_run":{"id":1,"name":"test","head_sha":"abc"}}`,
		"in progress": `{"action":"in_progress","workflow_run":{"id":1,"name":"test","head_sha":"abc"}}`,
		"check suite": `{"action":"completed","check_suite":{"id":42,"conclusion":"success","app":{"slug":"github-actions"}}}`,
	} {
		event := "workflow_run"
		if strings.Contains(body, "check_suite") {
			event = "check_suite"
		}
		_, err := hook(event, body)
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, name)
	}
}

func TestWorkflowRunsNeedActionsRead(t *testing.T) {
	p, fake := appProvider(t)
	fake.SetWorkflowRun(testRepo, githubtest.WorkflowRun{ID: 1, Name: "test", HeadSHA: "abc", Status: "completed", Conclusion: "success"})
	body := fmt.Sprintf(`{"action":"completed","workflow_run":{"id":1,"name":"test","head_branch":"b","head_sha":"abc","conclusion":"success"},`+
		`"repository":{"full_name":%q}}`, testRepo)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/github/x", strings.NewReader(body))
	r.Header.Set("X-Hub-Signature-256", sign(body))
	r.Header.Set("X-GitHub-Event", "workflow_run")
	ev, err := p.VerifyInboundWebhook(r)
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal)
	require.Equal(t, "read", fake.Grants()[0].Permissions["actions"])
}

type mapSecrets map[string]string

func (m mapSecrets) Secret(_ context.Context, name string) (string, error) {
	if v, ok := m[name]; ok {
		return v, nil
	}
	return "", plugin.ErrSecretNotSet
}

// ADR 0038: secrets are read where they are used, so rotating one in the
// store needs no new provider.
func TestSecretsRotate(t *testing.T) {
	secrets := mapSecrets{"TOKEN": "first", "HOOK": "s1"}
	p, err := New(t.Context(), Config{TokenEnv: "TOKEN", WebhookSecretEnv: "HOOK"}, plugin.Host{Secrets: secrets})
	require.NoError(t, err)
	tok, err := p.creds.apiToken(t.Context(), repoPath{})
	require.NoError(t, err)
	require.Equal(t, "first", tok)
	secrets["TOKEN"] = "second"
	tok, err = p.creds.apiToken(t.Context(), repoPath{})
	require.NoError(t, err)
	require.Equal(t, "second", tok)

	delete(secrets, "HOOK")
	_, err = p.VerifyInboundWebhook(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader("{}")))
	require.ErrorIs(t, err, scm.ErrNotSupported, "no webhook secret: no inbound webhooks")

	key1, _ := githubtest.AppKey()
	secrets["KEY"] = key1
	app, err := newAppAuth(t.Context(), &client{}, 7, plugin.Host{Secrets: secrets}.Var("KEY"), time.Now)
	require.NoError(t, err)
	k1, err := app.signingKey(t.Context())
	require.NoError(t, err)
	again, err := app.signingKey(t.Context())
	require.NoError(t, err)
	require.Same(t, k1, again, "an unchanged key is parsed once")
	rotated, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	secrets["KEY"] = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rotated)}))
	k2, err := app.signingKey(t.Context())
	require.NoError(t, err)
	require.True(t, k2.Equal(rotated), "a rotated key is used")
}

func evidenceStatus(sha string) scm.CommitStatus {
	return scm.CommitStatus{SHA: sha, Ref: "bloomery/run-1", Name: scm.EvidenceStatusName, State: scm.StatusFailure,
		Title: "Run failed", Summary: "**3 attestations**", DetailsURL: "https://b.example.com/runs/r1?tab=evidence", ExternalID: "r1"}
}

// ADR 0060: an App writes a check run and updates it on a repeat; another
// run's status on the same commit is a check run of its own.
func TestAppModeWritesCheckRuns(t *testing.T) {
	p, fake := appProvider(t)
	ctx := t.Context()
	st := evidenceStatus("f1")
	require.NoError(t, p.SetCommitStatus(ctx, ref(fake), st))
	runs := fake.Repo(testRepo).CheckRuns
	require.Len(t, runs, 1)
	require.Equal(t, githubtest.CheckRun{ID: runs[0].ID, AppID: testApp, Name: scm.EvidenceStatusName, HeadSHA: "f1", ExternalID: "r1",
		Conclusion: "failure", DetailsURL: st.DetailsURL, Title: "Run failed", Summary: "**3 attestations**"}, runs[0])

	st.State, st.Title = scm.StatusSuccess, "Evidence verified"
	require.NoError(t, p.SetCommitStatus(ctx, ref(fake), st))
	runs = fake.Repo(testRepo).CheckRuns
	require.Len(t, runs, 1, "a repeat updates the check run")
	require.Equal(t, "success", runs[0].Conclusion)
	require.Equal(t, "Evidence verified", runs[0].Title)
	require.Equal(t, 1, runs[0].Updates)

	other := st
	other.ExternalID, other.Summary, other.DetailsURL = "r2", "", ""
	require.NoError(t, p.SetCommitStatus(ctx, ref(fake), other))
	runs = fake.Repo(testRepo).CheckRuns
	require.Len(t, runs, 2, "another run's status is a check run of its own")
	require.Equal(t, "Evidence verified", runs[1].Summary, "the title stands in for a missing summary")
	require.Empty(t, fake.Repo(testRepo).Statuses, "an App writes no commit statuses")

	require.ErrorIs(t, p.SetCommitStatus(ctx, ref(fake), evidenceStatus("nope")), scm.ErrNotFound)
}

// ADR 0060: GitHub lets only Apps write check runs; with a token the
// provider writes a commit status instead.
func TestTokenModeWritesCommitStatuses(t *testing.T) {
	p, fake := tokenProvider(t)
	st := evidenceStatus("f1")
	require.NoError(t, p.SetCommitStatus(t.Context(), ref(fake), st))
	require.Equal(t, []githubtest.Status{{SHA: "f1", State: "failure", TargetURL: st.DetailsURL, Description: "Run failed",
		Context: scm.EvidenceStatusName}}, fake.Repo(testRepo).Statuses)
	require.Empty(t, fake.Repo(testRepo).CheckRuns)
	require.ErrorIs(t, p.SetCommitStatus(t.Context(), ref(fake), evidenceStatus("nope")), scm.ErrNotFound)
	require.Error(t, p.SetCommitStatus(t.Context(), ref(fake), scm.CommitStatus{SHA: "f1"}), "an invalid status is refused")
	require.Len(t, fake.Repo(testRepo).Statuses, 1, "before it reaches GitHub")
}

// A permission error is not mistaken for an unknown commit: the server
// retries it.
func TestCheckRunPermissionErrorIsNotNotFound(t *testing.T) {
	p, fake := tokenProvider(t)
	p.appID = testApp // a token cannot write check runs
	err := p.SetCommitStatus(t.Context(), ref(fake), evidenceStatus("f1"))
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrNotFound)
	require.ErrorContains(t, err, "403")
}
