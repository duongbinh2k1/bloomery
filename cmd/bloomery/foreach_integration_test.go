//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

const foreachWorkflow = `
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: fan, scope: project/code}
spec:
  inputs:
    stories: {type: array, items: {type: object}}
  start: build
  nodes:
    build:
      type: foreach
      items: inputs.stories
      maxParallel: 2
      integrate: {strategy: sequential, onConflict: fail}
      template:
        type: agent
        agent: coder
        sandbox: box
        prompt: "Implement story ${{ item.id }}"
      next: check
    check: {type: script, sandbox: box, run: "test -f story-S1.txt && test -f story-S3.txt"}
`

// Each story writes its own file; S2 and S3 also edit shared.txt, which
// conflicts when the conflict scenario gives them different contents.
func foreachMock(conflict bool) string {
	s3 := "shared by S2\n"
	if conflict {
		s3 = "shared by S3\n"
	}
	return `nodes:
  build[0]:
    files: [{path: story-S1.txt, content: "{{prompt}}\n"}]
  build[1]:
    files: [{path: story-S2.txt, content: "{{prompt}}\n"}, {path: shared.txt, content: "shared by S2\n"}]
  build[2]:
    files: [{path: story-S3.txt, content: "{{prompt}}\n"}, {path: shared.txt, content: "` + strings.TrimSpace(s3) + `\n"}]
`
}

type foreachRun struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Branch string `json:"branch"`
	Error  *struct {
		Code, Message, Node string
	} `json:"error"`
	Nodes []struct {
		Key       string         `json:"key"`
		Status    string         `json:"status"`
		ItemIndex *int           `json:"itemIndex"`
		Outputs   map[string]any `json:"outputs"`
	} `json:"nodes"`
}

type foreachOpts struct {
	conflict    bool
	onBaseMoved string
	// moveMain pushes a commit to main while the children run (S1 sleeps).
	moveMain bool
	server   func(*serveConfig)
}

func startForeach(t *testing.T, conflict bool) (runner, string, foreachRun) {
	t.Helper()
	return startForeachWith(t, foreachOpts{conflict: conflict})
}

func startForeachWith(t *testing.T, o foreachOpts) (runner, string, foreachRun) {
	t.Helper()
	server, users := startServerWith(t, o.server)
	r := runner{t: t, server: server, users: users}
	mock := foreachMock(o.conflict)
	if o.moveMain {
		mock = strings.Replace(mock, "  build[0]:\n", "  build[0]:\n    sleep: 2s\n", 1)
	}
	bare := e2eRepo(t, mock)
	res := e2eResources(t, bare)
	raw, err := os.ReadFile(res)
	require.NoError(t, err)
	wf := foreachWorkflow
	if o.onBaseMoved != "" {
		wf = strings.Replace(wf, "  start: build\n", "  start: build\n  onBaseMoved: "+o.onBaseMoved+"\n", 1)
	}
	path := filepath.Join(t.TempDir(), "fan.yaml")
	require.NoError(t, os.WriteFile(path, append(raw, wf...), 0o600))
	r.must("admin", "apply", "-f", path)
	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])
	var v foreachRun
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "fan",
		"--input", `stories=[{"id":"S1"},{"id":"S2"},{"id":"S3"}]`, "-o", "json")), &v))
	if o.moveMain {
		work := filepath.Join(t.TempDir(), "w")
		gitE(t, filepath.Dir(work), "clone", bare, work)
		require.NoError(t, os.WriteFile(filepath.Join(work, "UPSTREAM.md"), []byte("moved\n"), 0o600))
		gitE(t, work, "add", ".")
		gitE(t, work, "commit", "-m", "someone else pushed to main")
		gitE(t, work, "push", "origin", "HEAD:main")
	}
	require.Eventually(t, func() bool {
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "get", v.ID, "-o", "json")), &v))
		return v.Status == "succeeded" || v.Status == "failed"
	}, 60*time.Second, 100*time.Millisecond)
	return r, bare, v
}

// DESIGN §8.2/§18.1: three children (two at a time) push their own
// branches; integrate merges them into the run branch in item order.
func TestForeachIntegrates(t *testing.T) {
	r, bare, v := startForeach(t, false)
	require.Equal(t, "succeeded", v.Status, "%+v", v)
	children := 0
	for _, n := range v.Nodes {
		if n.ItemIndex != nil {
			children++
			require.Equal(t, "succeeded", n.Status)
		}
	}
	require.Equal(t, 3, children)
	for _, f := range []string{"story-S1.txt", "story-S2.txt", "story-S3.txt"} {
		require.Contains(t, gitE(t, bare, "show", v.Branch+":"+f), "Implement story S")
	}
	merges := gitE(t, bare, "log", "--merges", "--format=%s", "main.."+v.Branch)
	require.Equal(t, []string{
		"bloomery: merge " + v.Branch + "-build-1-2 into " + v.Branch,
		"bloomery: merge " + v.Branch + "-build-1-1 into " + v.Branch,
		"bloomery: merge " + v.Branch + "-build-1-0 into " + v.Branch,
	}, strings.Split(merges, "\n"), "merged in item order")

	// Children have their own node attestations (build#1[i]); the chain verifies.
	out := r.must("alice", "evidence", "verify-run", v.ID)
	require.Contains(t, out, "(5 task, 5 node, 1 run)", "3 children + integrate + check tasks; foreach, 3 children, check nodes")
}

// M7 DoD: a merge conflict fails the node with the conflicting files.
func TestForeachMergeConflict(t *testing.T) {
	_, bare, v := startForeach(t, true)
	require.Equal(t, "failed", v.Status)
	require.NotNil(t, v.Error)
	require.Equal(t, "merge_conflict", v.Error.Code)
	require.Equal(t, "build", v.Error.Node)
	require.Contains(t, v.Error.Message, "shared.txt")
	require.Contains(t, v.Error.Message, v.Branch+"-build-1-2")
	_, err := gitOut(t.Context(), bare, "rev-parse", "--verify", v.Branch+":story-S3.txt")
	require.Error(t, err, "the conflicting merge is not pushed")
}

// DESIGN §18.1: the default branch moved while the children ran. With
// onBaseMoved: fail the integrate task fails with base_moved; with the
// default (ignore) the run succeeds. Both emit branch.moved.
func TestForeachBaseMoved(t *testing.T) {
	for _, tc := range []struct{ policy, status, code string }{{"fail", "failed", "base_moved"}, {"", "succeeded", ""}} {
		t.Run("onBaseMoved="+tc.policy, func(t *testing.T) {
			t.Setenv("FOREACH_HOOK_SECRET", "s")
			var mu sync.Mutex
			var events []map[string]any
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var e map[string]any
				_ = json.NewDecoder(r.Body).Decode(&e)
				mu.Lock()
				events = append(events, e)
				mu.Unlock()
			}))
			t.Cleanup(hook.Close)
			_, _, v := startForeachWith(t, foreachOpts{moveMain: true, onBaseMoved: tc.policy, server: func(sc *serveConfig) {
				sc.EventSinks = []server.EventSinkConfig{{Name: "hook", Plugin: "webhook", Types: []string{"dev.bloomery.branch.moved"},
					Config: map[string]any{"url": hook.URL, "secretEnv": "FOREACH_HOOK_SECRET"}}}
				sc.Events = server.EventsConfig{PollInterval: 20 * time.Millisecond}
			}})
			require.Equal(t, tc.status, v.Status, "%+v", v)
			if tc.code != "" {
				require.Equal(t, tc.code, v.Error.Code)
				require.Contains(t, v.Error.Message, "main moved from")
			}
			require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(events) > 0 }, 10*time.Second, 20*time.Millisecond)
			mu.Lock()
			data := events[0]["data"].(map[string]any)
			mu.Unlock()
			require.Equal(t, "main", data["defaultBranch"])
			require.Equal(t, "integrate", data["kind"])
			require.NotEqual(t, data["baseCommit"], data["head"])
		})
	}
}

// The open-MR action checks the default branch too: with onBaseMoved: fail
// it opens no merge request.
func TestOpenMRBaseMoved(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, strings.Replace(greetMock, "  impl:\n", "  impl:\n    sleep: 2s\n", 1))
	res := e2eResources(t, bare)
	raw, err := os.ReadFile(res)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(res, []byte(strings.Replace(string(raw), "  start: impl\n", "  start: impl\n  onBaseMoved: fail\n", 1)), 0o600))
	r.must("admin", "apply", "-f", res)
	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])
	var v foreachRun
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
	work := filepath.Join(t.TempDir(), "w")
	gitE(t, filepath.Dir(work), "clone", bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "UPSTREAM.md"), []byte("moved\n"), 0o600))
	gitE(t, work, "add", ".")
	gitE(t, work, "commit", "-m", "someone else pushed to main")
	gitE(t, work, "push", "origin", "HEAD:main")
	require.Eventually(t, func() bool {
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "get", v.ID, "-o", "json")), &v))
		return v.Status == "succeeded" || v.Status == "failed"
	}, 30*time.Second, 100*time.Millisecond)
	require.Equal(t, "failed", v.Status)
	require.Equal(t, "base_moved", v.Error.Code)
	require.Equal(t, "mr", v.Error.Node)
	mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
	require.NoError(t, err)
	require.Empty(t, mrs)
}
