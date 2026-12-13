//go:build integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// examples/real-run (a BA → SA → developer flow with a real agent) passes
// admission as shipped, once its repository placeholder is filled in, and
// the policy it names reaches the workflow.
func TestRealRunExampleApplies(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	raw, err := os.ReadFile("../../examples/real-run/resources.yaml")
	require.NoError(t, err)
	require.Contains(t, string(raw), "__REPO__")
	dir := t.TempDir()
	res := strings.ReplaceAll(string(raw), "__REPO__", e2eRepo(t, ""))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "resources.yaml"), []byte(res), 0o600))

	r.must("admin", "apply", "-f", dir)
	got := r.must("admin", "policy", "explain", "--project", "todo-web", "--workflow", "build-feature")
	require.Contains(t, got, "deepseek-flash")
}

// examples/real-run/cli (one workflow per `cli` profile) passes admission
// as shipped, and its policy allows the four harnesses.
func TestRealRunCLIExampleApplies(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	raw, err := os.ReadFile("../../examples/real-run/cli/resources.yaml")
	require.NoError(t, err)
	dir := t.TempDir()
	res := strings.ReplaceAll(string(raw), "__REPO__", e2eRepo(t, ""))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "resources.yaml"), []byte(res), 0o600))

	r.must("admin", "apply", "-f", dir)
	for _, wf := range []string{"greet-codex", "greet-gemini", "greet-opencode", "greet-aider"} {
		got := r.must("admin", "policy", "explain", "--project", "todo-cli", "--workflow", wf)
		require.Contains(t, got, "deepseek-flash-openai", wf)
		require.Contains(t, got, "opencode", wf)
	}
}

// examples/real-run/starters (the starter pack on two small projects)
// passes admission as shipped together with the pack, and the module
// proxy is reachable from ledger's sandbox only.
func TestRealRunStartersExampleApplies(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	raw, err := os.ReadFile("../../examples/real-run/starters/resources.yaml")
	require.NoError(t, err)
	dir := t.TempDir()
	res := strings.NewReplacer("__BOOKINGS__", e2eRepo(t, ""), "__LEDGER__", e2eRepo(t, "")).Replace(string(raw))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "resources.yaml"), []byte(res), 0o600))
	for _, f := range []string{"starter-pack.yaml", "quality-pack.yaml", "review-pack.yaml"} {
		pack, err := os.ReadFile(filepath.Join("../../examples/starters", f))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), pack, 0o600))
	}

	r.must("admin", "apply", "-f", dir)
	ledger := r.must("admin", "policy", "explain", "--project", "ledger", "--workflow", "upgrade-deps")
	require.Contains(t, ledger, "registry")
	bookings := r.must("admin", "policy", "explain", "--project", "bookings", "--workflow", "fix-issue")
	require.Contains(t, bookings, "deepseek-flash")
	require.NotContains(t, bookings, "registry")
	// Every workflow of the packs a project adopts resolves for it; the
	// node layers carry the checks and protected paths (ADR 0075).
	for project, workflows := range map[string][]string{
		"bookings": {"fix-issue", "upgrade-deps", "refresh-docs", "migrate-framework", "review-mr"},
		"ledger":   {"fix-issue", "upgrade-deps", "refresh-docs", "migrate-framework", "raise-test-coverage", "fix-scanner-finding"},
	} {
		for _, wf := range workflows {
			r.must("admin", "policy", "explain", "--project", project, "--workflow", wf)
		}
	}
	coverage := r.must("admin", "policy", "explain", "--project", "ledger", "--workflow", "raise-test-coverage", "--node", "add-tests")
	require.Contains(t, coverage, "coverage")
	scan := r.must("admin", "policy", "explain", "--project", "ledger", "--workflow", "fix-scanner-finding", "--node", "fix")
	require.Contains(t, scan, ".trivyignore")
	docs := r.must("admin", "policy", "explain", "--project", "bookings", "--workflow", "refresh-docs", "--node", "refresh")
	require.Contains(t, docs, "**/*.py")
	review := r.must("admin", "policy", "explain", "--project", "bookings", "--workflow", "review-mr", "--node", "review")
	require.Contains(t, review, "Grep")
	require.NotContains(t, review, "Bash")
}
