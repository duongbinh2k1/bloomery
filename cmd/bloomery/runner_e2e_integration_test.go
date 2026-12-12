//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/duongbinh2k1/bloomery/internal/authn"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
	bloomeryrunner "github.com/duongbinh2k1/bloomery/runner"
)

func gitE(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// e2eRepo is a bare repository whose main branch scripts the mock harness.
func e2eRepo(t *testing.T, mock string) string {
	t.Helper()
	dir := t.TempDir()
	bare := filepath.Join(dir, "code.git")
	gitE(t, dir, "init", "--bare", "-b", "main", bare)
	w := filepath.Join(dir, "w")
	gitE(t, dir, "clone", bare, w)
	require.NoError(t, os.MkdirAll(filepath.Join(w, ".bloomery"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(w, ".bloomery", "mock.yaml"), []byte(mock), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(w, "README.md"), []byte("# demo\n"), 0o600))
	gitE(t, w, "add", ".")
	gitE(t, w, "commit", "-m", "init")
	gitE(t, w, "push", "origin", "HEAD:main")
	return bare
}

func e2eResources(t *testing.T, bare string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "e2e.yaml")
	doc := `apiVersion: bloomery.dev/v1alpha1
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
metadata: {name: code, scope: unit/dev}
spec: {repo: {provider: local, url: "` + bare + `"}, members: [alice], defaultBranch: main}
---
apiVersion: bloomery.dev/v1alpha1
kind: AgentProfile
metadata: {name: coder, scope: unit/dev}
spec: {harness: mock, maxTurns: 10}
---
apiVersion: bloomery.dev/v1alpha1
kind: SandboxTemplate
metadata: {name: box, scope: org}
spec: {image: local, isolation: process}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: build, scope: project/code}
spec:
  start: impl
  nodes:
    impl: {type: agent, agent: coder, sandbox: box, prompt: "add a greeting", produces: [docs/notes.md], next: mr}
    mr: {type: action, action: scm.openMergeRequest, with: {title: "Add greeting"}}
`
	require.NoError(t, os.WriteFile(p, []byte(doc), 0o600))
	return p
}

// startRunner runs a runner in-process until the returned cancel is called.
func startRunner(t *testing.T, server, dir, token string, opts ...func(*bloomeryrunner.Config)) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cfg := bloomeryrunner.Config{
		Server: server, Name: filepath.Base(dir), JoinToken: token,
		CredentialFile: filepath.Join(dir, "secrets", "credential"), KeyFile: filepath.Join(dir, "secrets", "runner.key"),
		CacheDir: filepath.Join(dir, "cache"), WorkDir: filepath.Join(dir, "work"),
	}
	for _, o := range opts {
		o(&cfg)
	}
	r, err := bloomeryrunner.New(ctx, cfg, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func taskCommits(t *testing.T, bare, branch string) []string {
	t.Helper()
	out := gitE(t, bare, "log", "--format=%H %(trailers:key=Bloomery-Task,valueonly,separator=)", "main.."+branch)
	var shas []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			shas = append(shas, l)
		}
	}
	return shas
}

const greetMock = `nodes:
  impl:
    files:
      - {path: greeting.txt, content: "hello from {{node}}\n"}
      - {path: docs/notes.md, content: "# notes\n\n{{prompt}}\n"}
    outputs: {summary: "added greeting"}
`

// The runner leases the agent task, runs the mock harness in a process
// sandbox, commits with the task trailer and pushes the run branch; the
// server's action worker then opens a local merge request.
func TestRunnerEndToEnd(t *testing.T) {
	server, users := startServerWith(t, func(c *serveConfig) { c.PublicURL = "https://bloomery.example.com" })
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, greetMock)
	r.must("admin", "apply", "-f", e2eResources(t, bare))
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
	got := r.waitFor(v.ID, "success", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)

	// M8: the UI reads the run's graph, tasks and their logs over the API.
	alice, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	api := newAuthClient(t, server)
	bearer := map[string]string{"Authorization": "Bearer " + alice}
	status, run := api.call("bloomery.v1.RunService/GetRun", `{"id":"`+v.ID+`"}`, bearer)
	require.Equal(t, http.StatusOK, status, run)
	require.NotEmpty(t, run["run"].(map[string]any)["graph"].(map[string]any)["edges"])
	status, tl := api.call("bloomery.v1.RunService/ListTasks", `{"runId":"`+v.ID+`"}`, bearer)
	require.Equal(t, http.StatusOK, status, tl)
	tasks := tl["tasks"].([]any)
	require.NotEmpty(t, tasks)
	first := tasks[0].(map[string]any)
	require.Equal(t, "succeeded", first["status"])
	status, logs := api.call("bloomery.v1.RunService/GetTaskLogs", `{"runId":"`+v.ID+`","taskId":"`+first["id"].(string)+`"}`, bearer)
	require.Equal(t, http.StatusOK, status, logs)
	require.NotEmpty(t, logs["chunks"])

	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	commits := taskCommits(t, bare, branch)
	require.Len(t, commits, 1)
	require.Equal(t, "hello from impl", gitE(t, bare, "show", branch+":greeting.txt"))
	mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
	require.NoError(t, err)
	require.Len(t, mrs, 1)
	require.Equal(t, "Add greeting", mrs[0].Title)
	require.Equal(t, branch, mrs[0].SourceBranch)

	// DESIGN §18.2: once the run attestation exists the server comments the
	// verification result on the merge request, once.
	require.Eventually(t, func() bool {
		mrs, err = scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
		return err == nil && len(mrs[0].Comments) > 0
	}, 10*time.Second, 50*time.Millisecond)
	body := mrs[0].Comments[0].Body
	require.Contains(t, body, "Bloomery evidence verified")
	require.Contains(t, body, v.ID)
	require.Contains(t, body, "1 run")
	time.Sleep(1500 * time.Millisecond)
	mrs, err = scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
	require.NoError(t, err)
	require.Len(t, mrs[0].Comments, 1, "commented once")

	// ADR 0060: the merge request's commit shows the evidence status, with
	// a link to the run's evidence.
	var statuses []scmlocal.CommitStatus
	require.Eventually(t, func() bool {
		statuses, err = scmlocal.New(scmlocal.Config{}).CommitStatuses(t.Context(), scm.RepoRef{Provider: "local", URL: bare}, mrs[0].SourceSHA)
		return err == nil && len(statuses) > 0
	}, 10*time.Second, 50*time.Millisecond)
	require.Len(t, statuses, 1)
	st := statuses[0].CommitStatus
	require.Equal(t, scm.EvidenceStatusName, st.Name)
	require.Equal(t, scm.StatusSuccess, st.State)
	require.Equal(t, "Evidence verified; run succeeded", st.Title)
	require.Equal(t, "https://bloomery.example.com/runs/"+v.ID+"?tab=evidence", st.DetailsURL)
	require.Equal(t, branch, st.Ref)
	require.Equal(t, v.ID, st.ExternalID)
	require.Contains(t, st.Summary, "Bloomery evidence verified")
}

// M3 DoD 2: a runner dies mid-task; the lease expires, another runner
// re-leases the task and completes it, with exactly one commit.
// M9: a runner whose sandbox is an out-of-process plugin runs the same
// workflow to the same result.
func TestRunnerWithExternalSandboxPlugin(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "sandbox-echo")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, greetMock)
	r.must("admin", "apply", "-f", e2eResources(t, bare))
	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0], func(c *bloomeryrunner.Config) {
		c.Plugins = map[string]pluginhost.External{"echo": {Path: bin}}
		c.Sandbox.Plugin = "echo"
	})
	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
	got := r.waitFor(v.ID, "success", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)
	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	require.Equal(t, "hello from impl", gitE(t, bare, "show", branch+":greeting.txt"))
}

func TestRunnerCrashReleasesTask(t *testing.T) {
	server, users := startServerWith(t, func(c *serveConfig) { c.RunnerLease = 2 * time.Second })
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, strings.Replace(greetMock, "  impl:\n", "  impl:\n    sleep: 3s\n", 1))
	r.must("admin", "apply", "-f", e2eResources(t, bare))

	dirA := t.TempDir()
	stopA := startRunner(t, server, dirA, strings.Fields(r.must("admin", "runner-token", "create"))[0])
	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
	// Wait until runner A is inside the task (its workspace exists), then kill it.
	require.Eventually(t, func() bool {
		entries, _ := os.ReadDir(filepath.Join(dirA, "work"))
		return len(entries) > 0
	}, 20*time.Second, 20*time.Millisecond)
	stopA()

	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])
	var got runView
	require.Eventually(t, func() bool {
		got = r.get(v.ID)
		return got.Status == "succeeded" || got.Status == "failed"
	}, 45*time.Second, 100*time.Millisecond)
	require.Equal(t, "succeeded", got.Status, "%+v", got)
	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	require.Len(t, taskCommits(t, bare, branch), 1, "no duplicate commits")
}

// ADR 0032: a change holding a secret fails its task and is never pushed.
// ADR 0033: the secret the agent printed is cut out of the task's logs.
func TestSecretIsNotPushed(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	// Built at run time so no token-shaped string sits in the source.
	tok := "gh" + "p_" + strings.Repeat("aB3dE5fG7h", 4)[:36]
	bare := e2eRepo(t, `nodes:
  impl:
    files:
      - {path: deploy.sh, content: "export GITHUB_TOKEN=`+tok+`\n"}
      - {path: docs/notes.md, content: "# notes\n"}
    commands: ["echo using `+tok+` for the push"]
`)
	r.must("admin", "apply", "-f", e2eResources(t, bare))
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	var v runView
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
	got := r.waitFor(v.ID, "end", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "failed", got.Status)
	alice, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	status, tl := newAuthClient(t, server).call("bloomery.v1.RunService/ListTasks", `{"runId":"`+v.ID+`"}`,
		map[string]string{"Authorization": "Bearer " + alice})
	require.Equal(t, http.StatusOK, status, tl)
	task := tl["tasks"].([]any)[0].(map[string]any)
	require.Equal(t, "secret_detected", task["error"].(map[string]any)["code"], "%v", task)
	require.Contains(t, task["error"].(map[string]any)["message"], "deploy.sh:1")
	require.NotContains(t, fmt.Sprint(tl), tok)
	status, logs := newAuthClient(t, server).call("bloomery.v1.RunService/GetTaskLogs", `{"runId":"`+v.ID+`","taskId":"`+task["id"].(string)+`"}`,
		map[string]string{"Authorization": "Bearer " + alice})
	require.Equal(t, http.StatusOK, status, logs)
	require.Contains(t, fmt.Sprint(logs), "using [REDACTED] for the push")
	require.NotContains(t, fmt.Sprint(logs), tok)

	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	refs := gitE(t, bare, "for-each-ref", "--format=%(refname)", "refs/heads/"+branch)
	if refs != "" {
		require.Empty(t, taskCommits(t, bare, branch), "nothing was pushed")
	}
	show := r.must("alice", "run", "get", v.ID, "-o", "json")
	require.NotContains(t, show, tok)
}
