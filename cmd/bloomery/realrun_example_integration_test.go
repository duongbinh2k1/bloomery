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
	pack, err := os.ReadFile("../../examples/starters/starter-pack.yaml")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pack.yaml"), pack, 0o600))

	r.must("admin", "apply", "-f", dir)
	ledger := r.must("admin", "policy", "explain", "--project", "ledger", "--workflow", "upgrade-deps")
	require.Contains(t, ledger, "registry")
	bookings := r.must("admin", "policy", "explain", "--project", "bookings", "--workflow", "fix-issue")
	require.Contains(t, bookings, "deepseek-flash")
	require.NotContains(t, bookings, "registry")
}
