//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

const starterMock = `nodes:
  implement:
    files:
      - {path: fix.txt, content: "fixed by {{node}}\n"}
  upgrade:
    files:
      - {path: docs/upgrades.md, content: "# Upgrades\n\n- none needed\n"}
  refresh:
    files:
      - {path: docs/usage.md, content: "# Usage\n"}
  plan:
    files:
      - {path: docs/migration-plan.md, content: "# Plan\n"}
    outputs:
      steps: [{title: "Swap the logger", detail: "Use log/slog in main.go"}]
  migrate:
    files:
      - {path: migrated.txt, content: "done\n"}
  add-tests:
    files:
      - {path: tests/test_settle.py, content: "# tests\n"}
  fix:
    files:
      - {path: fix-finding.txt, content: "fixed\n"}
  review:
    outputs:
      verdict: request-changes
      summary: add_many is not all-or-none.
      findings:
        - {severity: major, path: bookings/schedule.py, line: 35, title: Partial adds, detail: Roll back on Conflict.}
      comment: "Partial adds on Conflict: roll back."
`

// starterDir writes the three starter packs and the example project,
// pointed at bare, into a directory to apply. extra is added to the
// project's spec (verify commands).
func starterDir(t *testing.T, bare, extra string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"starter-pack.yaml", "quality-pack.yaml", "review-pack.yaml"} {
		raw, err := os.ReadFile(filepath.Join("../../examples/starters", f))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), raw, 0o600))
	}
	project, err := os.ReadFile("../../examples/starters/my-project.yaml")
	require.NoError(t, err)
	require.Contains(t, string(project), "/path/to/your/repo")
	p := strings.Replace(string(project), "/path/to/your/repo", bare, 1)
	p = strings.Replace(p, "  # verify:\n", extra+"  # verify:\n", 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "my-project.yaml"), []byte(p), 0o600))
	return dir
}

// The starter packs (examples/starters, ADR 0031, ADR 0075) run as
// shipped: the example project adopts all three, every workflow resolves
// from its pack, goes through its reviews and opens a pull request, or
// for review-mr comments on the merge request it reviewed.
func TestStarterPackEndToEnd(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, starterMock)
	r.must("admin", "apply", "-f", starterDir(t, bare, "  verify: {commands: {coverage: \"true\", scan: \"true\"}}\n"))
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	// run starts a workflow as user and approves each human node in turn.
	run := func(user, workflow string, approvals []string, inputs ...string) string {
		args := []string{"run", "start", "--project", "my-app", "--workflow", workflow, "-o", "json"}
		for _, in := range inputs {
			args = append(args, "--input", in)
		}
		var v runView
		require.NoError(t, json.Unmarshal([]byte(r.must(user, args...)), &v))
		for _, node := range approvals {
			r.waitFor(v.ID, node, func(rv runView) bool { return rv.node(node, 1) == "waiting_approval" })
			r.must("bob", "inbox", "approve", v.ID, node)
		}
		got := r.waitFor(v.ID, "end", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
		require.Equal(t, "succeeded", got.Status, "%s: %+v", workflow, got)
		return v.ID
	}
	review := []string{"review"}
	fix := run("alice", "fix-issue", review, "title=Greeting is misspelled", "details=It says helo.")
	upgrade := run("alice", "upgrade-deps", review)
	docs := run("alice", "refresh-docs", review, "scope=docs/usage.md")
	migrate := run("alice", "migrate-framework", []string{"approve-plan", "review"}, "from=log", "to=log/slog")
	coverage := run("alice", "raise-test-coverage", review, "target=settle.py")
	finding := run("alice", "fix-scanner-finding", review, "finding=cache.go:23:9: copylocks", "title=Fix copylocks in Cache")

	branch := func(id string) string { return "bloomery/run-" + strings.ReplaceAll(id, "-", "")[:12] }
	local := scmlocal.New(scmlocal.Config{})
	repo := scm.RepoRef{Provider: "local", URL: bare}
	mrs, err := local.ListMergeRequests(t.Context(), repo)
	require.NoError(t, err)
	titles := map[string]string{}
	for _, mr := range mrs {
		titles[mr.SourceBranch] = mr.Title
	}
	require.Equal(t, map[string]string{
		branch(fix): "Greeting is misspelled", branch(upgrade): "Upgrade dependencies",
		branch(docs): "Refresh documentation", branch(migrate): "Migrate from log to log/slog",
		branch(coverage): "Raise test coverage of settle.py", branch(finding): "Fix copylocks in Cache",
	}, titles)
	require.Equal(t, "fixed by implement", gitE(t, bare, "show", branch(fix)+":fix.txt"))
	require.Equal(t, "# Plan", gitE(t, bare, "show", branch(migrate)+":docs/migration-plan.md"))

	// review-mr comments on the merge request of the fix-issue run; bob
	// both asks for the review and confirms it.
	target, err := local.ListMergeRequests(t.Context(), repo)
	require.NoError(t, err)
	n := target[0].Number
	reviewed := run("bob", "review-mr", []string{"confirm"},
		"mergeRequest="+strconv.Itoa(n), "diff=--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", "title=Fix the greeting")
	mrs, err = local.ListMergeRequests(t.Context(), repo)
	require.NoError(t, err)
	require.Len(t, mrs, 6, "review-mr opens no merge request")
	comments := mrs[n-1].Comments
	require.NotEmpty(t, comments)
	body := comments[len(comments)-1].Body
	require.Contains(t, body, "Partial adds on Conflict: roll back.")
	require.Contains(t, body, "Verdict: request-changes.")
	require.Contains(t, body, reviewed)
}

// raise-test-coverage sends a change outside test files to scope-review
// instead of the usual review (ADR 0046, ADR 0075).
func TestStarterCoverageRoutesNonTestChanges(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, "nodes:\n  add-tests:\n    files:\n      - {path: settle.go, content: \"package ledger\\n\"}\n      - {path: settle_test.go, content: \"package ledger\\n\"}\n")
	r.must("admin", "apply", "-f", starterDir(t, bare, "  verify: {commands: {coverage: \"true\"}}\n"))
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	var v runView
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "my-app",
		"--workflow", "raise-test-coverage", "--input", "target=settle.go", "-o", "json")), &v))
	got := r.waitFor(v.ID, "scope-review", func(rv runView) bool { return rv.node("scope-review", 1) == "waiting_approval" })
	require.Empty(t, got.node("review", 1))
}

// A project that adopts starter-quality without a coverage command fails
// raise-test-coverage's agent task (check_missing): the check is required,
// not skipped.
func TestStarterCoverageRequiresTheCheck(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, starterMock)
	r.must("admin", "apply", "-f", starterDir(t, bare, ""))
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	var v runView
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "my-app",
		"--workflow", "raise-test-coverage", "--input", "target=x", "-o", "json")), &v))
	got := r.waitFor(v.ID, "end", func(rv runView) bool { return rv.Status == "failed" || rv.Status == "succeeded" })
	require.Equal(t, "failed", got.Status)
	require.Contains(t, r.must("admin", "run", "get", v.ID), `required check "coverage" has no command`)
}
