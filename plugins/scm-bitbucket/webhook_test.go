package scmbitbucket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/plugins/scm-bitbucket/bitbuckettest"
)

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// deliver sends a signed webhook.
func deliver(t *testing.T, p *Provider, event, body string) (scm.InboundEvent, error) {
	t.Helper()
	return deliverSigned(t, p, event, body, sign(testSecret, body))
}

func deliverSigned(t *testing.T, p *Provider, event, body, signature string) (scm.InboundEvent, error) {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/bitbucket/x", strings.NewReader(body))
	r.Header.Set("X-Event-Key", event)
	r.Header.Set("X-Request-UUID", "req-1")
	if signature != "" {
		r.Header.Set("X-Hub-Signature", signature)
	}
	return p.VerifyInboundWebhook(r)
}

// The example Atlassian's webhook documentation gives.
func TestSignatureMatchesDocumentedExample(t *testing.T) {
	require.True(t, validSignature("It's a Secret to Everybody", []byte("Hello World!"),
		"sha256=a4771c39fbe90f317c7824e83ddef3caae9cb3d976c214ace1f2937e133263c9"))
}

func TestSignature(t *testing.T) {
	body := []byte(`{"a":1}`)
	good := sign(testSecret, string(body))
	require.True(t, validSignature(testSecret, body, good))
	for name, header := range map[string]string{
		"missing":        "",
		"no method":      strings.TrimPrefix(good, "sha256="),
		"other method":   "sha1=" + strings.TrimPrefix(good, "sha256="),
		"upper method":   "SHA256=" + strings.TrimPrefix(good, "sha256="),
		"not hex":        "sha256=zz",
		"other secret":   sign("other", string(body)),
		"truncated":      good[:len(good)-2],
		"other body":     sign(testSecret, `{"a":2}`),
		"github's style": "sha256 " + strings.TrimPrefix(good, "sha256="),
	} {
		require.False(t, validSignature(testSecret, body, header), name)
	}
}

func TestVerifyRejectsAndIgnores(t *testing.T) {
	p, _ := fakeProvider(t, Config{})
	body := mergedBody("MERGED")
	_, err := deliverSigned(t, p, "pullrequest:fulfilled", body, sign("wrong", body))
	require.ErrorContains(t, err, "X-Hub-Signature")
	_, err = deliverSigned(t, p, "pullrequest:fulfilled", body, "")
	require.ErrorContains(t, err, "X-Hub-Signature", "a webhook without a secret is refused")
	for _, event := range []string{"repo:push", "pullrequest:created", "pullrequest:comment_created", "issue:comment_created",
		"issue:updated", "pullrequest:rejected", ""} {
		_, err = deliver(t, p, event, `{}`)
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, event)
	}
	_, err = deliver(t, p, "pullrequest:fulfilled", `{`)
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrIgnoredEvent)

	t.Setenv("T_NO_SECRET", "")
	q, err := New(t.Context(), Config{APIURL: "https://x", TokenEnv: "T_BITBUCKET_TOKEN", WebhookSecretEnv: "T_NO_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	_, err = q.VerifyInboundWebhook(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
	require.ErrorIs(t, err, scm.ErrNotSupported, "no secret configured: no webhooks")
}

func mergedBody(state string) string {
	return `{"actor":{"type":"user","nickname":"alice"},"pullrequest":{"id":7,"state":"` + state + `",` +
		`"source":{"branch":{"name":"bloomery/run-1"},"commit":{"hash":"d3022fc0ca3d"}},` +
		`"destination":{"branch":{"name":"main"}},"merge_commit":{"hash":"764413d85e29"}},"repository":{"full_name":"acme/app"}}`
}

func TestMergedPullRequest(t *testing.T) {
	p, _ := fakeProvider(t, Config{})
	ev, err := deliver(t, p, "pullrequest:fulfilled", mergedBody("MERGED"))
	require.NoError(t, err)
	require.Equal(t, scm.InboundEvent{Signal: scm.SignalMRMerged, Branch: "bloomery/run-1", MergedMR: "7", DeliveryID: "req-1",
		Payload: map[string]any{"mergeRequest": "7", "sha": "764413d85e29"}}, ev)
	_, err = deliver(t, p, "pullrequest:fulfilled", mergedBody("DECLINED"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
	for _, event := range []string{"pullrequest:updated", "pullrequest:comment_created", "pullrequest:approved"} {
		_, err = deliver(t, p, event, mergedBody("MERGED"))
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, "%s on a merged pull request is not a merge", event)
	}
	_, err = deliver(t, p, "pullrequest:fulfilled", strings.Replace(mergedBody("MERGED"), `"id":7`, `"id":0`, 1))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent)
}

// statusBody is a repo:commit_status_* payload as documented, plus refname
// (part of the commit status resource).
func statusBody(key, state, refname string) string {
	return `{"actor":{"type":"user"},"repository":{"full_name":"acme/app"},"commit_status":{"name":"Unit tests","state":"` + state +
		`","key":"` + key + `","refname":"` + refname + `","url":"https://ci.example.com/b/1","type":"build",` +
		`"links":{"commit":{"href":"http://api.bitbucket.org/2.0/repositories/acme/app/commit/` + headRun + `"},` +
		`"self":{"href":"http://api.bitbucket.org/2.0/repositories/acme/app/commit/` + headRun + `/statuses/build/` + key + `"}}}}`
}

func ciPayload(key, state string) map[string]any {
	return map[string]any{"ref": "bloomery/run-1", "sha": headRun, "pipelineId": key, "status": state, "name": "Unit tests",
		"url": "https://ci.example.com/b/1"}
}

func TestCommitStatusStates(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "tests", State: "SUCCESSFUL"})
	for state, want := range map[string]string{
		"SUCCESSFUL": scm.SignalPipelineSucceeded,
		"FAILED":     scm.SignalPipelineFailed,
		"STOPPED":    scm.SignalPipelineFailed,
	} {
		for _, event := range []string{"repo:commit_status_created", "repo:commit_status_updated"} {
			ev, err := deliver(t, p, event, statusBody("tests", state, "bloomery/run-1"))
			require.NoError(t, err, state)
			require.Equal(t, scm.InboundEvent{Signal: want, Branch: "bloomery/run-1", DeliveryID: "req-1",
				Payload: ciPayload("tests", state)}, ev, state)
		}
	}
	for _, state := range []string{"INPROGRESS", "successful", ""} {
		_, err := deliver(t, p, "repo:commit_status_updated", statusBody("tests", state, "bloomery/run-1"))
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, state)
	}
	ev, err := deliver(t, p, "repo:commit_status_updated", statusBody("tests", "FAILED", ""))
	require.NoError(t, err)
	require.Empty(t, ev.Branch, "a status without a ref names no branch")
	_, err = deliver(t, p, "repo:commit_status_updated",
		strings.Replace(statusBody("tests", "FAILED", ""), "/commit/"+headRun+`"`, `/x"`, 1))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "no commit, nothing to decide")
}

// A commit's CI succeeds once every counted build status on it is
// SUCCESSFUL; Bloomery's own evidence status never counts (ADR 0060).
func TestCommitStatusCombines(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "tests", State: "SUCCESSFUL"})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "lint", State: "INPROGRESS"})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: scm.EvidenceStatusName, State: "FAILED"})
	_, err := deliver(t, p, "repo:commit_status_updated", statusBody("tests", "SUCCESSFUL", "bloomery/run-1"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "lint is still running")
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "lint", State: "FAILED"})
	_, err = deliver(t, p, "repo:commit_status_updated", statusBody("tests", "SUCCESSFUL", "bloomery/run-1"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "lint failed: its own event reported it")
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "lint", State: "SUCCESSFUL"})
	ev, err := deliver(t, p, "repo:commit_status_updated", statusBody("tests", "SUCCESSFUL", "bloomery/run-1"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal, "the failed evidence status does not count")

	for _, state := range []string{"SUCCESSFUL", "FAILED"} {
		_, err = deliver(t, p, "repo:commit_status_updated", statusBody(scm.EvidenceStatusName, state, "bloomery/run-1"))
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, "Bloomery's own status is never CI")
	}

	// With ciKeys only those keys decide.
	q, fake := fakeProvider(t, Config{CIKeys: []string{"tests"}})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "lint", State: "INPROGRESS"})
	ev, err = deliver(t, q, "repo:commit_status_updated", statusBody("tests", "SUCCESSFUL", "bloomery/run-1"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal, "lint is not counted")
	_, err = deliver(t, q, "repo:commit_status_updated", statusBody("lint", "FAILED", "bloomery/run-1"))
	require.ErrorIs(t, err, scm.ErrIgnoredEvent, "nor are its failures")
}

// The event is newer than the listing: the status it reports decides for
// its own key, and a failure fails the commit while others still run.
func TestCommitStatusEventWins(t *testing.T) {
	p, fake := fakeProvider(t, Config{})
	fake.SetStatus(testRepo, bitbuckettest.Status{Commit: headRun, Key: "tests", State: "INPROGRESS"})
	ev, err := deliver(t, p, "repo:commit_status_updated", statusBody("tests", "SUCCESSFUL", "bloomery/run-1"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineSucceeded, ev.Signal, "the listing still shows the old state of this key")
	ev, err = deliver(t, p, "repo:commit_status_updated", statusBody("lint", "FAILED", "bloomery/run-1"))
	require.NoError(t, err)
	require.Equal(t, scm.SignalPipelineFailed, ev.Signal, "tests is still running: lint's failure decides")
}

func TestCommitStatusListingFails(t *testing.T) {
	p, _ := fakeProvider(t, Config{})
	body := strings.Replace(statusBody("tests", "SUCCESSFUL", "x"), `"full_name":"acme/app"`, `"full_name":"acme/gone"`, 1)
	_, err := deliver(t, p, "repo:commit_status_updated", body)
	require.Error(t, err)
	require.NotErrorIs(t, err, scm.ErrIgnoredEvent, "an API failure is retried by Bitbucket, not acknowledged")
}
