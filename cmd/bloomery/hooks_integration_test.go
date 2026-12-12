//go:build integration

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
	"github.com/duongbinh2k1/bloomery/plugins/scm-bitbucket/bitbuckettest"
	"github.com/duongbinh2k1/bloomery/plugins/scm-github/githubtest"
	"github.com/duongbinh2k1/bloomery/plugins/scm-gitlab/gitlabtest"
)

const hookFixtures = `
apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: acme}
spec: {admins: [admin]}
---
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: dev, scope: org}
spec: {}
---
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: shop, scope: unit/dev}
spec: {repo: {provider: __PROVIDER__, url: __REPO__}, members: [admin]}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: deploy, scope: project/shop}
spec:
  start: deployed
  nodes:
    deployed: {type: wait, signal: ci.pipeline.succeeded, failOn: [ci.pipeline.failed]}
`

// DESIGN §21: POST /hooks/<provider>/<project> → the gitlab provider checks
// X-Gitlab-Token and maps a finished pipeline to a signal that wakes the
// run's wait node. No Bloomery token is needed.
func TestInboundHookSignalsRuns(t *testing.T) {
	t.Setenv("HOOKS_GITLAB_TOKEN", "glpat-test")
	t.Setenv("HOOKS_GITLAB_SECRET", "hook-secret")
	fake := gitlabtest.New("glpat-test")
	t.Cleanup(fake.Close)
	prodSHA := strings.Repeat("a", 40)
	fake.AddProject("acme/shop", map[string]string{"main": prodSHA})
	dir := t.TempDir()
	fixtures := filepath.Join(dir, "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "gitlab", "__REPO__", fake.URL+"/acme/shop.git").Replace(hookFixtures)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))

	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "gitlab": {"url": fake.URL, "tokenEnv": "HOOKS_GITLAB_TOKEN", "webhookSecretEnv": "HOOKS_GITLAB_SECRET"}}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)
	var started struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &started))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "waiting_signal")
	}, 20*time.Second, 50*time.Millisecond)

	postWith := func(path, token, event, uuid, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+path, strings.NewReader(body))
		require.NoError(t, err)
		if token != "" {
			req.Header.Set("X-Gitlab-Token", token)
		}
		req.Header.Set("X-Gitlab-Event", event)
		if uuid != "" {
			req.Header.Set("X-Gitlab-Event-UUID", uuid)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	post := func(path, token, event, body string) int {
		code, _ := postWith(path, token, event, "", body)
		return code
	}
	pipeline := func(ref, sha, status string) string {
		return fmt.Sprintf(`{"object_kind":"pipeline","object_attributes":{"id":7,"ref":%q,"sha":%q,"status":%q}}`, ref, sha, status)
	}
	const ph = "Pipeline Hook"
	prod := pipeline(started.Branch, prodSHA, "success")
	require.Equal(t, http.StatusUnauthorized, post("/hooks/gitlab/shop", "wrong", ph, prod), "the provider rejects a bad token")
	require.Equal(t, http.StatusNotFound, post("/hooks/gitlab/nope", "hook-secret", ph, prod), "unknown project")
	require.Equal(t, http.StatusNotFound, post("/hooks/github/shop", "hook-secret", ph, prod), "provider not configured")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", "Push Hook", `{}`), "other events are ignored")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", ph, pipeline(started.Branch, prodSHA, "running")), "unfinished pipelines are ignored")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", ph, pipeline("other", prodSHA, "success")), "another branch: accepted, no run")
	code, body := postWith("/hooks/gitlab/shop", "hook-secret", ph, "uuid-1", prod)
	require.Equal(t, http.StatusAccepted, code)
	require.Contains(t, body, `"signals":["`, "delivered to the run")
	code, body = postWith("/hooks/gitlab/shop", "hook-secret", ph, "uuid-1", prod)
	require.Equal(t, http.StatusAccepted, code)
	require.JSONEq(t, `{"duplicate":true}`, body, "a replayed delivery id is ignored")
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "SUCCEEDED")
	}, 20*time.Second, 50*time.Millisecond, "the pipeline completes the run")

	var failing struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &failing))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", failing.ID), "waiting_signal")
	}, 20*time.Second, 50*time.Millisecond)
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", ph, pipeline(failing.Branch, prodSHA, "failed")))
	require.Eventually(t, func() bool {
		out := mustCLI(t, "run", "get", failing.ID)
		return strings.Contains(out, "FAILED") && strings.Contains(out, "received ci.pipeline.failed")
	}, 20*time.Second, 50*time.Millisecond, "failOn: a failed pipeline fails the wait at once")
}

// ADR 0028, 0035: the github provider checks X-Hub-Signature-256 and maps
// the commit's GitHub Actions workflow runs, taken together, to the same
// signal and payload keys as GitLab, so the same workflow waits on either
// SCM.
func TestInboundGitHubHookSignalsRuns(t *testing.T) {
	const secret = "gh-hook-secret"
	t.Setenv("HOOKS_GITHUB_TOKEN", "ghp_test")
	t.Setenv("HOOKS_GITHUB_SECRET", secret)
	fake := githubtest.New("ghp_test")
	t.Cleanup(fake.Close)
	prodSHA := strings.Repeat("a", 40)
	fake.AddRepo("acme/shop", map[string]string{"main": prodSHA})
	fixtures := filepath.Join(t.TempDir(), "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "github", "__REPO__", "https://github.com/acme/shop.git").Replace(hookFixtures)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))

	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "github": {"apiURL": fake.URL, "tokenEnv": "HOOKS_GITHUB_TOKEN", "webhookSecretEnv": "HOOKS_GITHUB_SECRET"}}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)
	var started struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &started))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "waiting_signal")
	}, 20*time.Second, 50*time.Millisecond)

	post := func(key, event, delivery, body string) int {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(body))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/hooks/github/shop", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", delivery)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	set := func(id int64, name, status, conclusion string) {
		fake.SetWorkflowRun("acme/shop", githubtest.WorkflowRun{ID: id, Name: name, HeadSHA: prodSHA, HeadBranch: started.Branch,
			Status: status, Conclusion: conclusion})
	}
	completed := func(id int64, name string) string {
		return fmt.Sprintf(`{"action":"completed","workflow_run":{"id":%d,"name":%q,"head_branch":%q,"head_sha":%q,"status":"completed",`+
			`"conclusion":"success"},"repository":{"full_name":"acme/shop"}}`, id, name, started.Branch, prodSHA)
	}
	set(1, "test", "completed", "success")
	set(2, "lint", "in_progress", "")
	require.Equal(t, http.StatusUnauthorized, post("wrong", "workflow_run", "d-0", completed(1, "test")), "a bad signature is rejected")
	require.Equal(t, http.StatusAccepted, post(secret, "ping", "d-1", `{"zen":"hi"}`), "ping is acknowledged")
	require.Equal(t, http.StatusAccepted, post(secret, "workflow_run", "d-2", completed(1, "test")))
	time.Sleep(300 * time.Millisecond)
	require.Contains(t, mustCLI(t, "run", "get", started.ID), "waiting_signal", "lint is still running on the commit")
	set(2, "lint", "completed", "success")
	require.Equal(t, http.StatusAccepted, post(secret, "workflow_run", "d-3", completed(2, "lint")))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "SUCCEEDED")
	}, 20*time.Second, 50*time.Millisecond, "every workflow run on the commit passed")
}

// ADR 0061: the bitbucket provider checks X-Hub-Signature and maps the
// commit's build statuses, taken together, to the same signal and payload
// keys as GitLab, so the same workflow waits on Bitbucket Cloud too.
func TestInboundBitbucketHookSignalsRuns(t *testing.T) {
	const secret = "bb-hook-secret"
	t.Setenv("HOOKS_BITBUCKET_TOKEN", "bb-test")
	t.Setenv("HOOKS_BITBUCKET_SECRET", secret)
	fake := bitbuckettest.New("bb-test")
	t.Cleanup(fake.Close)
	prodSHA := strings.Repeat("a", 40)
	fake.AddRepo("acme/shop", map[string]string{"main": prodSHA})
	fixtures := filepath.Join(t.TempDir(), "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "bitbucket", "__REPO__", "https://bitbucket.org/acme/shop.git").Replace(hookFixtures)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))

	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "bitbucket": {"apiURL": fake.URL, "tokenEnv": "HOOKS_BITBUCKET_TOKEN",
			"webhookSecretEnv": "HOOKS_BITBUCKET_SECRET"}}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)
	var started struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &started))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "waiting_signal")
	}, 20*time.Second, 50*time.Millisecond)

	post := func(key, event, delivery, body string) int {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(body))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/hooks/bitbucket/shop", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Hub-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-Event-Key", event)
		req.Header.Set("X-Request-UUID", delivery)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	set := func(key, state string) {
		fake.SetStatus("acme/shop", bitbuckettest.Status{Commit: prodSHA, Key: key, State: state, Refname: started.Branch})
	}
	finished := func(key string) string {
		return fmt.Sprintf(`{"repository":{"full_name":"acme/shop"},"commit_status":{"key":%q,"state":"SUCCESSFUL","refname":%q,`+
			`"links":{"commit":{"href":"https://api.bitbucket.org/2.0/repositories/acme/shop/commit/%s"}}}}`, key, started.Branch, prodSHA)
	}
	set("test", "SUCCESSFUL")
	set("lint", "INPROGRESS")
	require.Equal(t, http.StatusUnauthorized, post("wrong", "repo:commit_status_updated", "d-0", finished("test")), "a bad signature is rejected")
	require.Equal(t, http.StatusAccepted, post(secret, "repo:push", "d-1", `{}`), "other events are acknowledged")
	require.Equal(t, http.StatusAccepted, post(secret, "repo:commit_status_updated", "d-2", finished("test")))
	time.Sleep(300 * time.Millisecond)
	require.Contains(t, mustCLI(t, "run", "get", started.ID), "waiting_signal", "lint is still running on the commit")
	set("lint", "SUCCESSFUL")
	require.Equal(t, http.StatusAccepted, post(secret, "repo:commit_status_updated", "d-3", finished("lint")))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "SUCCEEDED")
	}, 20*time.Second, 50*time.Millisecond, "every build status on the commit passed")
}

// ADR 0057: a CI outside the SCM (here Jenkins, for a GitLab repository)
// posts a signed {ref, sha, status} to /hooks/ci/<project>. It becomes the
// signal GitLab's own pipelines send, for the runs on that branch; the
// engine then applies the commit rule of ADR 0035 to it unchanged.
func TestInboundCIHookSignalsRuns(t *testing.T) {
	const secret = "jenkins-ci-secret-0123"
	t.Setenv("HOOKS_GITLAB_TOKEN", "glpat-test")
	t.Setenv("BLOOMERY_CI_SHOP", secret)
	fake := gitlabtest.New("glpat-test")
	t.Cleanup(fake.Close)
	prodSHA := strings.Repeat("a", 40)
	fake.AddProject("acme/shop", map[string]string{"main": prodSHA})
	fixtures := filepath.Join(t.TempDir(), "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "gitlab", "__REPO__", fake.URL+"/acme/shop.git",
		"members: [admin]}", "members: [admin], ci: {webhookSecretEnv: BLOOMERY_CI_SHOP}}").Replace(hookFixtures)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "gitlab": {"url": fake.URL, "tokenEnv": "HOOKS_GITLAB_TOKEN"}}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)
	start := func() (id, branch string) {
		var r struct {
			ID     string `json:"id"`
			Branch string `json:"branch"`
		}
		require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &r))
		require.Eventually(t, func() bool {
			return strings.Contains(mustCLI(t, "run", "get", r.ID), "waiting_signal")
		}, 20*time.Second, 50*time.Millisecond)
		return r.ID, r.Branch
	}
	post := func(path, key, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set(webhooksig.Header, webhooksig.Sign([]byte(key), time.Now(), []byte(body)))
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	result := func(branch, sha, status string) string {
		return fmt.Sprintf(`{"ref":%q,"sha":%q,"status":%q,"name":"jenkins #7","url":"https://jenkins.example/job/shop/7/"}`, branch, sha, status)
	}

	id, branch := start()
	ok := result(branch, prodSHA, "succeeded")
	code, _ := post("/hooks/ci/shop", "", ok)
	require.Equal(t, http.StatusUnauthorized, code, "unsigned")
	code, _ = post("/hooks/ci/shop", "wrong-secret-0123456", ok)
	require.Equal(t, http.StatusUnauthorized, code, "signed with another secret")
	code, _ = post("/hooks/ci/nope", secret, ok)
	require.Equal(t, http.StatusNotFound, code, "unknown project")
	code, _ = post("/hooks/ci/shop", secret, `{"ref":"x","sha":"abc","status":"succeeded"}`)
	require.Equal(t, http.StatusBadRequest, code, "a malformed result")
	code, _ = post("/hooks/ci/shop", secret, strings.Repeat(" ", 1<<20+1))
	require.Equal(t, http.StatusRequestEntityTooLarge, code, "bodies are bounded like other webhooks")
	code, body := post("/hooks/ci/shop", secret, result("other", prodSHA, "succeeded"))
	require.Equal(t, http.StatusAccepted, code)
	require.JSONEq(t, `{"signals":[]}`, body, "another branch: accepted, no run")
	time.Sleep(300 * time.Millisecond)
	require.Contains(t, mustCLI(t, "run", "get", id), "waiting_signal")
	code, body = post("/hooks/ci/shop", secret, ok)
	require.Equal(t, http.StatusAccepted, code)
	require.Contains(t, body, `"signals":["`)
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", id), "SUCCEEDED")
	}, 20*time.Second, 50*time.Millisecond, "the CI result for the run's commit completes it")

	id, branch = start()
	code, _ = post("/hooks/ci/shop", secret, result(branch, prodSHA, "failed"))
	require.Equal(t, http.StatusAccepted, code)
	require.Eventually(t, func() bool {
		out := mustCLI(t, "run", "get", id)
		return strings.Contains(out, "FAILED") && strings.Contains(out, "received ci.pipeline.failed")
	}, 20*time.Second, 50*time.Millisecond, "failOn: a failed result fails the wait at once")
}

const triageWorkflow = `
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: triage, scope: project/shop}
spec:
  inputs: {requirement: {type: string, required: true}}
  triggers:
    issue:
      label: bloomery
      inputs: {requirement: "${{ issue.title }}: ${{ issue.body }} (by ${{ issue.actor }})"}
  start: done
  nodes:
    done: {type: wait, signal: never}
`

// ADR 0029: a linked GitHub login starts runs from an issue label or a
// "/bloomery run" comment, as its Bloomery user; replies say why not.
func TestGitHubIssueTriggersStartRuns(t *testing.T) {
	const secret = "gh-hook-secret"
	t.Setenv("HOOKS_GITHUB_TOKEN", "ghp_test")
	t.Setenv("HOOKS_GITHUB_SECRET", secret)
	fake := githubtest.New("ghp_test")
	t.Cleanup(fake.Close)
	fake.AddRepo("acme/shop", map[string]string{"main": strings.Repeat("a", 40)})
	issue := fake.AddIssue("acme/shop", "Add search")
	fixtures := filepath.Join(t.TempDir(), "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "github", "__REPO__", "https://github.com/acme/shop.git").Replace(hookFixtures + triageWorkflow)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "github": {"apiURL": fake.URL, "tokenEnv": "HOOKS_GITHUB_TOKEN", "webhookSecretEnv": "HOOKS_GITHUB_SECRET"}}
		sc.PublicURL = "https://bloomery.example.com"
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)

	deliveries := 0
	post := func(event, delivery, sender, senderType, extra string) (int, string) {
		if delivery == "" {
			deliveries++
			delivery = fmt.Sprintf("d-%d", deliveries)
		}
		body := fmt.Sprintf(`{%s"issue":{"number":%d,"title":"Add search","body":"Users need it","html_url":"https://github.com/acme/shop/issues/%d","user":{"login":"pm"},"labels":[]},"sender":{"login":%q,"type":%q}}`,
			extra, issue, issue, sender, senderType)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/hooks/github/shop", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", delivery)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	comment := func(sender, text string) (int, string) {
		return post("issue_comment", "", sender, "User", fmt.Sprintf(`"action":"created","comment":{"body":%q},`, text))
	}
	label := func(delivery, sender string) (int, string) {
		return post("issues", delivery, sender, "User", `"action":"labeled","label":{"name":"Bloomery"},`)
	}
	replies := func() []string { return fake.Repo("acme/shop").Issues[0].Comments }
	lastReply := func() string { r := replies(); require.NotEmpty(t, r); return r[len(r)-1] }

	code, body := comment("octocat", "/bloomery run triage")
	require.Equal(t, http.StatusAccepted, code)
	require.JSONEq(t, `{"runs":[]}`, body)
	require.Contains(t, lastReply(), "not linked to a Bloomery user", "an unlinked login starts nothing")

	out := mustCLI(t, "identity", "link", "github", "--login", "OctoCat")
	_, cmd, ok := strings.Cut(out, "/bloomery link ")
	require.True(t, ok, out)
	linkCmd := "/bloomery link " + strings.TrimSpace(cmd)
	comment("mallory", linkCmd)
	require.Contains(t, lastReply(), "not valid for your account", "a copied code is useless")
	comment("octocat", linkCmd)
	require.Contains(t, lastReply(), "@octocat is now linked to Bloomery user admin")
	require.Contains(t, mustCLI(t, "identity", "list"), "octocat")

	code, body = label("lbl-1", "octocat")
	require.Equal(t, http.StatusAccepted, code)
	var res struct{ Runs []string }
	require.NoError(t, json.Unmarshal([]byte(body), &res))
	require.Len(t, res.Runs, 1, "the label starts the workflow that declares it")
	require.Contains(t, lastReply(), "https://bloomery.example.com/runs/"+res.Runs[0])
	var run struct {
		TriggeredBy     string         `json:"triggeredBy"`
		Inputs          map[string]any `json:"inputs"`
		Source          string         `json:"source"`
		UntrustedInputs []string       `json:"untrustedInputs"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "get", res.Runs[0], "-o", "json")), &run))
	require.Equal(t, "admin", run.TriggeredBy, "the run is the linked user's")
	require.Equal(t, "Add search: Users need it (by octocat)", run.Inputs["requirement"])
	require.Equal(t, "issue", run.Source, "ADR 0041: the run records where it came from")
	require.Equal(t, []string{"requirement"}, run.UntrustedInputs, "the issue's text is untrusted")

	code, body = label("lbl-1", "octocat")
	require.Equal(t, http.StatusAccepted, code)
	require.JSONEq(t, `{"duplicate":true}`, body, "a redelivered webhook starts nothing twice")

	n := len(replies())
	comment("octocat", "/bloomery run deploy")
	require.Contains(t, lastReply(), "does not accept issue triggers")
	comment("octocat", "/bloomery dance")
	require.Contains(t, lastReply(), "Commands:")
	comment("octocat", "looks good to me")
	_, _ = post("issue_comment", "", "bloomery[bot]", "Bot", `"action":"created","comment":{"body":"/bloomery run triage"},`)
	require.Len(t, replies(), n+2, "plain comments and bots get no reply")

	mustCLI(t, "identity", "unlink", "github")
	_, body = label("", "octocat")
	require.JSONEq(t, `{"runs":[]}`, body, "unlinking revokes the trigger")
}

// ADR 0029, ADR 0056: the same issue triggers from GitLab's Issue Hook
// (labels added) and Note Hook (a new comment on an issue).
func TestGitLabIssueTriggersStartRuns(t *testing.T) {
	const secret = "gl-hook-secret"
	t.Setenv("HOOKS_GITLAB_TOKEN", "glpat-test")
	t.Setenv("HOOKS_GITLAB_SECRET", secret)
	fake := gitlabtest.New("glpat-test")
	t.Cleanup(fake.Close)
	fake.AddProject("acme/shop", map[string]string{"main": strings.Repeat("a", 40)})
	fake.AddUser(51, "pm")
	issue := fake.AddIssue("acme/shop", "Add search")
	fixtures := filepath.Join(t.TempDir(), "shop.yaml")
	yaml := strings.NewReplacer("__PROVIDER__", "gitlab", "__REPO__", fake.URL+"/acme/shop.git").Replace(hookFixtures + triageWorkflow)
	require.NoError(t, os.WriteFile(fixtures, []byte(yaml), 0o600))
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "gitlab": {"url": fake.URL, "tokenEnv": "HOOKS_GITLAB_TOKEN", "webhookSecretEnv": "HOOKS_GITLAB_SECRET"}}
		sc.PublicURL = "https://bloomery.example.com"
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)

	issueURL := fmt.Sprintf("%s/acme/shop/-/issues/%d", fake.URL, issue)
	user := func(name string) string {
		return fmt.Sprintf(`{"id":7,"name":%q,"username":%q,"email":"[REDACTED]"}`, name, name)
	}
	deliveries := 0
	post := func(event, uuid, body string) (int, string) {
		if uuid == "" {
			deliveries++
			uuid = fmt.Sprintf("u-%d", deliveries)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/hooks/gitlab/shop", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Gitlab-Token", secret)
		req.Header.Set("X-Gitlab-Event", event)
		req.Header.Set("X-Gitlab-Event-UUID", uuid)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	note := func(sender, target, text string) (int, string) {
		return post("Note Hook", "", fmt.Sprintf(`{"object_kind":"note","event_type":"note","user":%s,"project":{"path_with_namespace":"acme/shop"},`+
			`"object_attributes":{"note":%q,"noteable_type":%q,"system":false,"action":"create","url":"%s#note_1"},`+
			`"issue":{"iid":%d,"title":"Add search","description":"Users need it","author_id":51,"labels":[]}}`,
			user(sender), text, target, issueURL, issue))
	}
	labels := func(uuid, sender, previous, current string) (int, string) {
		return post("Issue Hook", uuid, fmt.Sprintf(`{"object_kind":"issue","event_type":"issue","user":%s,"project":{"path_with_namespace":"acme/shop"},`+
			`"object_attributes":{"iid":%d,"title":"Add search","description":"Users need it","url":%q,"author_id":51,"action":"update"},`+
			`"labels":%s,"changes":{"labels":{"previous":%s,"current":%s}}}`, user(sender), issue, issueURL, current, previous, current))
	}
	added := func(uuid, sender string) (int, string) {
		return labels(uuid, sender, `[{"title":"API"}]`, `[{"title":"API"},{"title":"ui"},{"title":"Bloomery"}]`)
	}
	replies := func() []string { return fake.Project("acme/shop").Issues[0].Notes }
	lastReply := func() string { r := replies(); require.NotEmpty(t, r); return r[len(r)-1] }

	code, body := note("octocat", "Issue", "/bloomery run triage")
	require.Equal(t, http.StatusAccepted, code)
	require.JSONEq(t, `{"runs":[]}`, body)
	require.Contains(t, lastReply(), "not linked to a Bloomery user", "an unlinked login starts nothing")

	out := mustCLI(t, "identity", "link", "gitlab", "--login", "octocat")
	_, cmd, ok := strings.Cut(out, "/bloomery link ")
	require.True(t, ok, out)
	linkCmd := "/bloomery link " + strings.TrimSpace(cmd)
	note("mallory", "Issue", linkCmd)
	require.Contains(t, lastReply(), "not valid for your account", "a copied code is useless")
	note("octocat", "Issue", linkCmd)
	require.Contains(t, lastReply(), "@octocat is now linked to Bloomery user admin")

	code, body = added("lbl-1", "octocat")
	require.Equal(t, http.StatusAccepted, code)
	var res struct{ Runs []string }
	require.NoError(t, json.Unmarshal([]byte(body), &res))
	require.Len(t, res.Runs, 1, "one of the labels added at once starts the workflow that declares it")
	require.Contains(t, lastReply(), "https://bloomery.example.com/runs/"+res.Runs[0])
	var run struct {
		TriggeredBy string         `json:"triggeredBy"`
		Inputs      map[string]any `json:"inputs"`
		Source      string         `json:"source"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "get", res.Runs[0], "-o", "json")), &run))
	require.Equal(t, "admin", run.TriggeredBy, "the run is the linked user's")
	require.Equal(t, "Add search: Users need it (by octocat)", run.Inputs["requirement"])
	require.Equal(t, "issue", run.Source)

	_, body = added("lbl-1", "octocat")
	require.JSONEq(t, `{"duplicate":true}`, body, "a redelivered webhook starts nothing twice")

	n := len(replies())
	code, body = labels("", "octocat", `[{"title":"Bloomery"},{"title":"ui"}]`, `[{"title":"ui"}]`)
	require.Equal(t, http.StatusAccepted, code)
	require.Empty(t, body, "removing a label is acknowledged and ignored")
	code, body = note("octocat", "MergeRequest", "/bloomery run triage")
	require.Equal(t, http.StatusAccepted, code)
	require.Empty(t, body, "a comment on a merge request is acknowledged and ignored")
	note("octocat", "Issue", "looks good to me")
	require.Len(t, replies(), n, "ignored events and plain comments get no reply")
	note("octocat", "Issue", "/bloomery run triage")
	require.Contains(t, lastReply(), "Started `triage` for admin")

	mustCLI(t, "identity", "unlink", "gitlab")
	_, body = added("", "octocat")
	require.JSONEq(t, `{"runs":[]}`, body, "unlinking revokes the trigger")
}
