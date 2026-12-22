package scmgitlab

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/plugins/scm-gitlab/gitlabtest"
)

func fakeProvider(t *testing.T, mode string) (*Provider, *gitlabtest.Server) {
	t.Helper()
	t.Setenv("T_GITLAB_TOKEN", "glpat-test")
	t.Setenv("T_GITLAB_SECRET", "s3cret")
	fake := gitlabtest.New("glpat-test")
	t.Cleanup(fake.Close)
	fake.AddProject("acme/sub/app", map[string]string{"main": "m1", "run/x": "f1"})
	p, err := New(t.Context(), Config{URL: fake.URL + "/", TokenEnv: "T_GITLAB_TOKEN", WebhookSecretEnv: "T_GITLAB_SECRET", TokenMode: mode}, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func repo(fake *gitlabtest.Server) scm.RepoRef {
	return scm.RepoRef{Provider: Name, URL: fake.URL + "/acme/sub/app.git"}
}

func TestProjectPath(t *testing.T) {
	for in, want := range map[string]string{
		"https://gitlab.example.com/acme/app.git":   "acme/app",
		"https://gitlab.example.com/acme/sub/app":   "acme/sub/app",
		"git@gitlab.example.com:acme/app.git":       "acme/app",
		"ssh://git@gitlab.example.com:2222/a/b.git": "a/b",
		"acme/app": "acme/app",
	} {
		got, err := ProjectPath(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	_, err := ProjectPath("https://gitlab.example.com/app.git")
	require.Error(t, err)
}

func TestNewChecksConfig(t *testing.T) {
	t.Setenv("T_EMPTY", "")
	_, err := New(t.Context(), Config{URL: "ftp://x", TokenEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "http(s)")
	_, err = New(t.Context(), Config{URL: "https://x", TokenEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "T_EMPTY", "names the variable, not its value")
	t.Setenv("T_SET", "tok")
	_, err = New(t.Context(), Config{URL: "https://x", TokenEnv: "T_SET", TokenMode: "bogus"}, plugin.Host{})
	require.ErrorContains(t, err, "tokenMode")
	_, err = New(t.Context(), Config{URL: "https://x", TokenEnv: "T_SET", Timeout: "-1s"}, plugin.Host{})
	require.ErrorContains(t, err, "timeout")
}

func TestIssueToken(t *testing.T) {
	p, fake := fakeProvider(t, TokenService)
	tok, err := p.IssueToken(t.Context(), repo(fake), scm.TokenScope{PushPrefix: "run/x", TTL: time.Minute})
	require.NoError(t, err)
	require.Equal(t, "glpat-test", tok.Value)
	require.Empty(t, tok.ID, "the service account's token is not revoked")
	require.Empty(t, fake.Project("acme/sub/app").Tokens)

	p, fake = fakeProvider(t, TokenProject)
	tok, err = p.IssueToken(t.Context(), repo(fake), scm.TokenScope{PushPrefix: "run/x"})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(tok.Value, "glpat-fake-"))
	toks := fake.Project("acme/sub/app").Tokens
	require.Len(t, toks, 1)
	require.Equal(t, []string{"write_repository"}, toks[0].Scopes)
	require.Equal(t, 30, toks[0].AccessLevel)
	require.Contains(t, toks[0].Name, "run/x")
	require.Equal(t, "1", tok.ID, "the project access token's id")
}

// apiStatus calls the fake's API with token and returns the HTTP status.
func apiStatus(t *testing.T, fake *gitlabtest.Server, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fake.URL+"/api/v4/projects/acme%2Fsub%2Fapp/repository/branches/main", nil)
	require.NoError(t, err)
	req.Header.Set("PRIVATE-TOKEN", token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// ADR 0070: a project access token stops working once revoked; revoking it
// again, or a token GitLab no longer knows, succeeds.
func TestRevokeToken(t *testing.T) {
	ctx := t.Context()
	p, fake := fakeProvider(t, TokenProject)
	tok, err := p.IssueToken(ctx, repo(fake), scm.TokenScope{PushPrefix: "run/x"})
	require.NoError(t, err)
	other, err := p.IssueToken(ctx, repo(fake), scm.TokenScope{PushPrefix: "run/y"})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, apiStatus(t, fake, tok.Value))

	fake.FailRevokes = 1
	require.ErrorContains(t, p.RevokeToken(ctx, repo(fake), tok.ID), "HTTP 500", "a failure is reported, to be retried")
	require.Equal(t, http.StatusOK, apiStatus(t, fake, tok.Value))

	require.NoError(t, p.RevokeToken(ctx, repo(fake), tok.ID))
	require.Equal(t, http.StatusUnauthorized, apiStatus(t, fake, tok.Value), "a revoked token no longer works")
	require.Equal(t, http.StatusOK, apiStatus(t, fake, other.Value), "only that token is revoked")
	require.NoError(t, p.RevokeToken(ctx, repo(fake), tok.ID), "revoking again succeeds")
	require.NoError(t, p.RevokeToken(ctx, repo(fake), "999"), "a token GitLab does not know counts as revoked")
	require.NoError(t, p.RevokeToken(ctx, repo(fake), ""), "no id: nothing to revoke")
	require.Error(t, p.RevokeToken(ctx, repo(fake), "../1"), "an id is a number")

	service, err := New(ctx, Config{URL: fake.URL, TokenEnv: "T_GITLAB_TOKEN"}, plugin.Host{})
	require.NoError(t, err)
	require.NoError(t, service.RevokeToken(ctx, repo(fake), other.ID))
	require.Equal(t, http.StatusUnauthorized, apiStatus(t, fake, other.Value),
		"a token issued before the provider moved to service mode is still revoked")
}

func TestMergeRequestsAndNotes(t *testing.T) {
	p, fake := fakeProvider(t, "")
	req := scm.MRRequest{Repo: repo(fake), SourceBranch: "run/x", TargetBranch: "main", Title: "T", Description: "D", IdempotencyKey: "k1"}
	mr, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "1", mr.ID)
	require.Equal(t, "f1", mr.SourceSHA)
	require.Contains(t, mr.URL, "/acme/sub/app/-/merge_requests/1")
	again, err := p.OpenMergeRequest(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, mr, again)
	other := req
	other.IdempotencyKey = "k2"
	mr2, err := p.OpenMergeRequest(t.Context(), other)
	require.NoError(t, err)
	require.Equal(t, "2", mr2.ID, "another key is another merge request")

	require.NoError(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: repo(fake), ID: "1"}, "verified ✓"))
	got := fake.Project("acme/sub/app").MergeRequests
	require.Equal(t, []string{"verified ✓"}, got[0].Notes)
	require.True(t, strings.HasPrefix(got[0].Description, "D\n\n<!-- bloomery-idempotency-key: k1 -->"))
	require.ErrorIs(t, p.CommentMergeRequest(t.Context(), scm.MRRef{Repo: repo(fake), ID: "../x"}, "x"), scm.ErrNotFound)

	_, err = p.GetBranchHead(t.Context(), scm.RepoRef{URL: fake.URL + "/acme/missing.git"}, "main")
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrBranchNotFound)
	require.NotContains(t, err.Error(), "glpat-test", "errors never carry the token")
}

func TestVerifyInboundWebhook(t *testing.T) {
	p, _ := fakeProvider(t, "")
	hook := func(token, event, body string) (scm.InboundEvent, error) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/gitlab/x", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", token)
		r.Header.Set("X-Gitlab-Event", event)
		return p.VerifyInboundWebhook(r)
	}
	body := func(ref, status string, tag bool) string {
		return `{"object_kind":"pipeline","object_attributes":{"id":42,"ref":"` + ref + `","sha":"abc","status":"` + status + `","tag":` + map[bool]string{true: "true", false: "false"}[tag] + `}}`
	}
	ev, err := hook("s3cret", "Pipeline Hook", body("run/x", "success", false))
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "run/x",
		Payload: map[string]any{"ref": "run/x", "sha": "abc", "pipelineId": int64(42), "status": "success"}}, ev)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/gitlab/x", strings.NewReader(body("run/x", "success", false)))
	r.Header.Set("X-Gitlab-Token", "s3cret")
	r.Header.Set("X-Gitlab-Event", "Pipeline Hook")
	r.Header.Set("X-Gitlab-Event-UUID", "6c3f…-uuid")
	ev, err = p.VerifyInboundWebhook(r)
	require.NoError(t, err)
	require.Equal(t, "6c3f…-uuid", ev.DeliveryID, "before GitLab 17.4")
	r.Body = io.NopCloser(strings.NewReader(body("run/x", "success", false)))
	r.Header.Set("Idempotency-Key", "delivery-1")
	ev, err = p.VerifyInboundWebhook(r)
	require.NoError(t, err)
	require.Equal(t, "delivery-1", ev.DeliveryID, "recursive webhooks share the event UUID, not the key")
	ev, err = hook("s3cret", "Merge Request Hook", `{"object_attributes":{"iid":7,"source_branch":"run/x","action":"merge","merge_commit_sha":"m1"}}`)
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: "run/x", MergedMR: "7",
		Payload: map[string]any{"mergeRequest": "7", "sha": "m1"}}, ev)
	_, err = hook("s3cret", "Merge Request Hook", `{"object_attributes":{"iid":7,"action":"open"}}`)
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	ev, err = hook("s3cret", "Pipeline Hook", body("v1", "failed", true))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineFailed, ev.Signal)
	require.Empty(t, ev.Branch, "a tag pipeline targets no branch")

	_, err = hook("nope", "Pipeline Hook", body("run/x", "success", false))
	require.Error(t, err)
	_, err = hook("s3cret", "Pipeline Hook", body("run/x", "running", false))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	_, err = hook("s3cret", "Push Hook", `{}`)
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	_, err = hook("s3cret", "Pipeline Hook", `{`)
	require.Error(t, err)

	t.Setenv("T_NO_SECRET", "")
	q, err := New(t.Context(), Config{URL: "https://x", TokenEnv: "T_GITLAB_TOKEN", WebhookSecretEnv: "T_NO_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	_, err = q.VerifyInboundWebhook(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
	require.ErrorIs(t, err, scm.ErrNotSupported, "no secret configured: no webhooks")
}

// ADR 0060: the status is an external job on the commit, in the branch's
// pipeline; the summary does not fit and is not sent.
func TestSetCommitStatus(t *testing.T) {
	p, fake := fakeProvider(t, "")
	st := scm.CommitStatus{SHA: "f1", Ref: "run/x", Name: scm.EvidenceStatusName, State: scm.StatusFailure, Title: "Run failed",
		Summary: "**long**", DetailsURL: "https://b.example.com/runs/r1?tab=evidence", ExternalID: "r1"}
	require.NoError(t, p.SetCommitStatus(t.Context(), repo(fake), st))
	st.State, st.Title, st.Ref, st.DetailsURL = scm.StatusSuccess, "Evidence verified", "", ""
	require.NoError(t, p.SetCommitStatus(t.Context(), repo(fake), st))
	require.Equal(t, []gitlabtest.CommitStatus{
		{SHA: "f1", Ref: "run/x", Name: scm.EvidenceStatusName, State: "failed", Description: "Run failed",
			TargetURL: "https://b.example.com/runs/r1?tab=evidence"},
		{SHA: "f1", Name: scm.EvidenceStatusName, State: "success", Description: "Evidence verified"},
	}, fake.Project("acme/sub/app").Statuses)
	st.SHA = "nope"
	require.ErrorIs(t, p.SetCommitStatus(t.Context(), repo(fake), st), scm.ErrNotFound)
}

// ADR 0060: the external pipeline GitLab creates for Bloomery's evidence
// status alone is not CI; a CI pipeline that also holds it still is.
func TestEvidencePipelineIsNotCI(t *testing.T) {
	p, _ := fakeProvider(t, "")
	hook := func(builds string) (scm.InboundEvent, error) {
		body := `{"object_kind":"pipeline","object_attributes":{"id":9,"ref":"run/x","sha":"f1","status":"success"},"builds":` + builds + `}`
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/gitlab/x", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", "s3cret")
		r.Header.Set("X-Gitlab-Event", "Pipeline Hook")
		return p.VerifyInboundWebhook(r)
	}
	_, err := hook(`[{"name":"bloomery/evidence","stage":"external"}]`)
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	ev, err := hook(`[{"name":"test","stage":"test"},{"name":"bloomery/evidence","stage":"external"}]`)
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal)
	ev, err = hook(`[]`)
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal, "a hook without builds is CI's")
}

// TestRealGitLab runs read-only calls against a real instance when
// GITLAB_URL, GITLAB_TOKEN and GITLAB_TEST_PROJECT (group/project) are set.
func TestRealGitLab(t *testing.T) {
	url, proj := os.Getenv("GITLAB_URL"), os.Getenv("GITLAB_TEST_PROJECT")
	if url == "" || os.Getenv("GITLAB_TOKEN") == "" || proj == "" {
		t.Skip("set GITLAB_URL, GITLAB_TOKEN and GITLAB_TEST_PROJECT to run against a real GitLab")
	}
	p, err := New(t.Context(), Config{URL: url}, plugin.Host{})
	require.NoError(t, err)
	r := scm.RepoRef{Provider: Name, URL: strings.TrimRight(url, "/") + "/" + proj + ".git"}
	branch := os.Getenv("GITLAB_TEST_BRANCH")
	if branch == "" {
		branch = "main"
	}
	head, err := p.GetBranchHead(t.Context(), r, branch)
	require.NoError(t, err)
	require.Len(t, head, 40)
	_, err = p.GetBranchHead(t.Context(), r, "bloomery-no-such-branch")
	require.ErrorIs(t, err, scm.ErrBranchNotFound)
}
