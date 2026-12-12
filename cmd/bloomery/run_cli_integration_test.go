//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// runner wraps CLI calls against one server as different users.
type runner struct {
	t      *testing.T
	server string
	users  string
}

func (r runner) as(user string, args ...string) (string, error) {
	r.t.Helper()
	return runCLI(r.t, append(args, "--server", r.server, "--as", user, "--users-file", r.users)...)
}

func (r runner) must(user string, args ...string) string {
	r.t.Helper()
	out, err := r.as(user, args...)
	require.NoError(r.t, err, out)
	return out
}

type runView struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Code string `json:"code"`
		Node string `json:"node"`
	} `json:"error"`
	Nodes []struct {
		Key      string `json:"key"`
		Visit    int    `json:"visit"`
		Status   string `json:"status"`
		Feedback string `json:"feedback"`
	} `json:"nodes"`
}

func (r runner) get(id string) runView {
	r.t.Helper()
	var v runView
	require.NoError(r.t, json.Unmarshal([]byte(r.must("alice", "run", "get", id, "-o", "json")), &v))
	return v
}

func (v runView) node(key string, visit int) string {
	for _, n := range v.Nodes {
		if n.Key == key && n.Visit == visit {
			return n.Status
		}
	}
	return ""
}

// waitFor polls until cond holds on the run (the engine runs in the server).
func (r runner) waitFor(id string, what string, cond func(runView) bool) runView {
	r.t.Helper()
	var v runView
	require.Eventually(r.t, func() bool { v = r.get(id); return cond(v) }, 20*time.Second, 50*time.Millisecond,
		"run %s: waiting for %s", id, what)
	return v
}

func (r runner) start(user string, extra ...string) string {
	r.t.Helper()
	var v runView
	out := r.must(user, append([]string{"run", "start", "--project", "core-gl", "--workflow", "release-approval",
		"--input", "version=1.4.0", "-o", "json"}, extra...)...)
	require.NoError(r.t, json.Unmarshal([]byte(out), &v))
	return v.ID
}

func waitingReview(visit int) func(runView) bool {
	return func(v runView) bool { return v.node("review", visit) == "waiting_approval" }
}

// TestRunCLI is the M2 DoD: a gate/human/wait workflow runs to completion
// through the CLI; a rejection returns to the right node with feedback; too
// many rejections fail the run.
func TestRunCLI(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	r.must("admin", "apply", "-f", "../../examples/getting-started.yaml")

	// Happy path: alice starts, bob (SA) approves, dave signals the deploy.
	id := r.start("alice")
	r.waitFor(id, "review", waitingReview(1))
	inbox := r.must("bob", "inbox", "list")
	require.Contains(t, inbox, id)
	require.Contains(t, inbox, "review")
	require.NotContains(t, r.must("alice", "inbox", "list"), id, "alice triggered the run (separation of duties) and is not SA")

	_, err := r.as("alice", "inbox", "approve", id, "review")
	require.ErrorContains(t, err, `does not hold job role "SA"`)
	_, err = r.as("admin", "inbox", "approve", id, "review")
	require.ErrorContains(t, err, "permission_denied", "admins may not approve without a project role")
	r.must("bob", "inbox", "approve", id, "review", "--comment", "lgtm")
	r.waitFor(id, "deploy wait", func(v runView) bool { return v.node("deploy", 1) == "waiting_signal" })

	r.must("dave", "run", "signal", id, "deployed", "--payload", `{"version":"0.9.0"}`)
	time.Sleep(300 * time.Millisecond)
	require.Equal(t, "waiting_signal", r.get(id).node("deploy", 1), "a non-matching signal is ignored")
	r.must("dave", "run", "signal", id, "deployed", "--payload", `{"version":"1.4.0"}`)
	v := r.waitFor(id, "success", func(v runView) bool { return v.Status == "succeeded" })
	require.Equal(t, "succeeded", v.node("triage", 1))
	out := r.must("alice", "run", "watch", id)
	require.Contains(t, out, "SUCCEEDED", "watch returns at once for a finished run")
	_, err = r.as("dave", "run", "signal", id, "deployed")
	require.ErrorContains(t, err, "run is succeeded")

	// Rejection: back to triage with the comment as feedback, then review again.
	id2 := r.start("erin")
	r.waitFor(id2, "review", waitingReview(1))
	_, err = r.as("bob", "inbox", "reject", id2, "review")
	require.ErrorContains(t, err, "a rejection needs a comment")
	// No approve here: once triage reruns, review's next visit waits and
	// would take it. A stale visit is refused in internal/runs (chat test).
	r.must("bob", "inbox", "reject", id2, "review", "--comment", "missing changelog")
	v = r.waitFor(id2, "second review", waitingReview(2))
	require.Equal(t, "rejected", v.node("review", 1))
	for _, n := range v.Nodes {
		if n.Key == "triage" && n.Visit == 2 {
			require.Equal(t, "missing changelog", n.Feedback)
		}
	}
	// maxRejects is 2: the third rejection fails the run.
	r.must("carol", "inbox", "reject", id2, "review", "--comment", "still missing")
	r.waitFor(id2, "third review", waitingReview(3))
	r.must("bob", "inbox", "reject", id2, "review", "--comment", "no")
	v = r.waitFor(id2, "failure", func(v runView) bool { return v.Status == "failed" })
	require.Equal(t, "max_rejects_exceeded", v.Error.Code)
	require.Equal(t, "review", v.Error.Node)
	_, err = r.as("erin", "run", "watch", id2)
	require.ErrorContains(t, err, "failed")

	// Hotfix skips the review.
	id3 := r.start("alice", "--input", "hotfix=true")
	r.waitFor(id3, "deploy wait", func(v runView) bool { return v.node("deploy", 1) == "waiting_signal" })
	require.Empty(t, r.get(id3).node("review", 1))

	// Cancel: dave may not (not owner, not the trigger); alice (trigger) may.
	_, err = r.as("dave", "run", "cancel", id3)
	require.ErrorContains(t, err, "permission_denied")
	r.must("alice", "run", "cancel", id3, "--reason", "wrong version")
	v = r.waitFor(id3, "canceled", func(v runView) bool { return v.Status == "canceled" })
	require.Equal(t, "canceled", v.node("deploy", 1))

	// Inputs are checked against the workflow.
	_, err = r.as("alice", "run", "start", "--project", "core-gl", "--workflow", "release-approval")
	require.ErrorContains(t, err, "inputs.version: required input is missing")
	_, err = r.as("alice", "run", "start", "--project", "core-gl", "--workflow", "release-approval", "--input", "version=1", "--input", "x=1")
	require.ErrorContains(t, err, "inputs.x")
	_, err = r.as("admin", "run", "start", "--project", "core-gl", "--workflow", "release-approval", "--input", "version=1")
	require.ErrorContains(t, err, "permission_denied", "admins may not run without a project role")
	_, err = r.as("alice", "run", "start", "--project", "core-gl", "--workflow", "nope", "--input", "version=1")
	require.ErrorContains(t, err, "not_found")

	// Idempotency-Key: same request → same run; different request → conflict.
	a := r.start("alice", "--idempotency-key", "k1")
	b := r.start("alice", "--idempotency-key", "k1")
	require.Equal(t, a, b)
	_, err = r.as("alice", "run", "start", "--project", "core-gl", "--workflow", "release-approval",
		"--input", "version=2", "--idempotency-key", "k1")
	require.ErrorContains(t, err, "key already used for a different request")

	list := r.must("alice", "run", "list", "--project", "core-gl")
	for _, x := range []string{id, id2, id3, a} {
		require.Contains(t, list, x)
	}
	require.Equal(t, 4, countLines(list)-1, fmt.Sprintf("four runs (the idempotent start made one):\n%s", list))
	require.NoError(t, func() error { _, err := r.as("alice", "audit", "verify"); return err }())
}

func countLines(s string) int {
	n := 0
	for _, c := range s {
		if c == '\n' {
			n++
		}
	}
	return n
}
