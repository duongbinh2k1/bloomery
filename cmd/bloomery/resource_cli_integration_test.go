//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/server"
	"github.com/duongbinh2k1/bloomery/internal/store"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// startServer runs a migrated server in-process and returns its URL.
// startServer serves with fresh dev users and sets BLOOMERY_TOKEN to the
// admin's token. It returns the URL and the users file path.
func startServer(t *testing.T) string {
	url, _ := startServerWithUsers(t)
	return url
}

func startServerWithUsers(t *testing.T) (string, string) {
	t.Helper()
	return startServerWith(t, nil)
}

// startServerWith lets a test adjust the server config before it starts.
func startServerWith(t *testing.T, adjust func(*serveConfig)) (string, string) {
	t.Helper()
	usersFile := filepath.Join(t.TempDir(), "users.yaml")
	users, _, err := authn.EnsureDevUsers(usersFile, authn.DevUserIDs)
	require.NoError(t, err)
	admin, err := authn.TokenFor(usersFile, "admin")
	require.NoError(t, err)
	t.Setenv(envToken, admin)
	ctx, cancel := context.WithCancel(t.Context())
	url := pgtest.Start(t)
	_, err = store.MigrateUp(ctx, url)
	require.NoError(t, err)
	addrs := make(chan string, 1)
	done := make(chan error, 1)
	sc := serveConfig{Listen: "127.0.0.1:0", DatabaseURL: url, Users: users,
		ArtifactStore: server.PluginConfig{Plugin: "fs", Config: map[string]any{"dir": t.TempDir()}},
		Signer:        server.DefaultSigner(filepath.Join(t.TempDir(), "server-key.pem"))}
	if adjust != nil {
		adjust(&sc)
	}
	go func() {
		done <- runServer(ctx, sc,
			slog.New(slog.DiscardHandler), func(a string) { addrs <- a })
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	select {
	case a := <-addrs:
		return "http://" + a, usersFile
	case err := <-done:
		t.Fatalf("server exited: %v", err)
	case <-time.After(time.Minute):
		t.Fatal("server did not start")
	}
	return "", ""
}

func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runCLI(t, args...)
	require.NoError(t, err, out)
	return out
}

// M1 DoD, end to end through the binary's commands and the Connect API.
func TestResourceCLI(t *testing.T) {
	server := startServer(t)
	t.Setenv("BLOOMERY_SERVER", server)

	// DoD 1: apply -f examples/ creates the sample org, units, project, policies and workflow.
	out := mustCLI(t, "apply", "-f", "../../examples/")
	for _, want := range []string{
		"Organization acme created",
		"Unit org/dev-center created",
		"Unit unit/dev-center/team-a created",
		"Project unit/dev-center/team-a/core-gl created",
		"Policy unit/dev-center/center-baseline created",
		"Workflow project/core-gl/feature-delivery created",
		"Workflow project/core-gl/release-approval created",
	} {
		require.Contains(t, out, want)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Equal(t, "Organization acme created", lines[0], "dependencies are applied first")
	require.True(t, strings.HasPrefix(lines[len(lines)-1], "Workflow "), "workflows are applied last")

	// Re-applying is a no-op.
	out = mustCLI(t, "apply", "-f", "../../examples/getting-started.yaml")
	require.NotContains(t, out, "created")
	require.NotContains(t, out, "updated")
	require.Equal(t, len(lines), strings.Count(out, "unchanged"))

	// DoD 2: the project policy raising maxTurns is rejected, naming field and layers.
	out, err := runCLI(t, "apply", "-f", "../../examples/negative/project-loosens-max-turns.yaml")
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed_precondition")
	require.Contains(t, err.Error(), "[POLICY_VIOLATION] agent.maxTurns: project/core-gl sets 60, looser than 40 set by unit/dev-center (ceiling)")
	require.Empty(t, out)

	// DoD 4: a workflow with an unbounded cycle is rejected.
	_, err = runCLI(t, "apply", "-f", "../../examples/negative/unbounded-cycle.yaml")
	require.ErrorContains(t, err, "[INVALID] spec.nodes: unbounded cycle check → write → check")

	// Dry run runs admission but writes nothing.
	_, err = runCLI(t, "apply", "--dry-run", "-f", "../../examples/negative/project-loosens-max-turns.yaml")
	require.ErrorContains(t, err, "POLICY_VIOLATION")
	tight := filepath.Join(t.TempDir(), "tight.yaml")
	require.NoError(t, os.WriteFile(tight, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: core-gl, scope: project/core-gl}
spec: {mandatory: {agent: {maxTurns: 10}}}
`), 0o600))
	require.Contains(t, mustCLI(t, "apply", "--dry-run", "-f", tight), "Policy project/core-gl/core-gl updated (dry run)")

	// DoD 3: explain prints each field with its source.
	out = mustCLI(t, "policy", "explain", "--project", "core-gl", "--workflow", "feature-delivery")
	for _, row := range []string{
		`agent.maxTurns\s+30\s+project/core-gl\s+40\s+unit/dev-center`,
		`agent.allowedHarnesses\s+\["claude-code","mock"\]\s+org\s+\["claude-code","mock"\]\s+org`,
		`budget.runUsdMax\s+50\s+unit/dev-center\s+50\s+unit/dev-center`,
		`task.timeoutMinutes\s+45\s+workflow/feature-delivery\s+-\s+-`,
		`approval.separationOfDuties\s+true\s+project/core-gl\s+true\s+project/core-gl`,
	} {
		require.Regexp(t, regexp.MustCompile(row), out)
	}
	require.NotContains(t, out, "Violations")

	// get: list and show.
	out = mustCLI(t, "get", "workflows", "--scope", "project/core-gl")
	require.Regexp(t, `Workflow\s+project/core-gl\s+feature-delivery\s+1`, out)
	out = mustCLI(t, "get", "policy", "center-baseline", "--scope", "unit/dev-center", "-o", "json")
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &doc))
	require.Equal(t, "Policy", doc["kind"])
	_, err = runCLI(t, "get", "policy", "nope", "--scope", "org")
	require.ErrorContains(t, err, "not_found")

	// delete, then the audit chain still verifies.
	out = mustCLI(t, "delete", "dataplan", "core-gl-seed", "--scope", "project/core-gl")
	require.Contains(t, out, "DataPlan project/core-gl/core-gl-seed deleted")
	out = mustCLI(t, "audit", "verify")
	require.Contains(t, out, "audit chain ok: "+strconv.Itoa(len(lines)+1)+" entries")
}

func TestSchemaExportIsLocal(t *testing.T) {
	out := mustCLI(t, "schema", "export", "workflow")
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &schema))
	require.Equal(t, "Workflow", schema["title"])

	dir := t.TempDir()
	out = mustCLI(t, "schema", "export", "--out", dir)
	require.Equal(t, len(api.Kinds()), strings.Count(out, ".json"), "one schema per kind")
}

func TestApplyRejectsBadFilesLocally(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
		return p
	}
	bad := write("bad.yaml", "apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: x, scope: org}\nspec: {colour: red}\n")
	_, err := runCLI(t, "apply", "-f", bad, "--server", "http://127.0.0.1:1")
	require.ErrorContains(t, err, "bad.yaml (document 1)")
	require.ErrorContains(t, err, "colour")

	dup := write("dup.yaml", "apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: x, scope: org}\nspec: {}\n---\n"+
		"apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: x, scope: org}\nspec: {}\n")
	_, err = runCLI(t, "apply", "-f", dup, "--server", "http://127.0.0.1:1")
	require.ErrorContains(t, err, "Unit org/x is also defined in")
}

// TestCLIAuthentication covers tokens and RBAC end to end (DESIGN §11).
func TestCLIAuthentication(t *testing.T) {
	server, users := startServerWithUsers(t)
	org := filepath.Join(t.TempDir(), "org.yaml")
	require.NoError(t, os.WriteFile(org, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: acme}
spec: {admins: [carol]}
`), 0o600))
	unit := filepath.Join(t.TempDir(), "unit.yaml")
	require.NoError(t, os.WriteFile(unit, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: team-a, scope: org}
spec: {admins: [dave]}
`), 0o600))

	t.Setenv(envToken, "")
	_, err := runCLI(t, "apply", "-f", org, "--server", server)
	require.ErrorContains(t, err, "unauthenticated")
	_, err = runCLI(t, "apply", "-f", org, "--server", server, "--token", "bly_wrong-token-of-enough-length")
	require.ErrorContains(t, err, "unauthenticated")

	_, err = runCLI(t, "apply", "-f", org, "--server", server, "--as", "alice", "--users-file", users)
	require.ErrorContains(t, err, "permission_denied")
	_, err = runCLI(t, "apply", "-f", org, "--server", server, "--as", "admin", "--users-file", users)
	require.NoError(t, err)
	// carol became org-admin through the Organization resource.
	_, err = runCLI(t, "apply", "-f", unit, "--server", server, "--as", "carol", "--users-file", users)
	require.NoError(t, err)
	out, err := runCLI(t, "get", "units", "--server", server, "--as", "erin", "--users-file", users)
	require.NoError(t, err, "authenticated users may read configuration")
	require.Contains(t, out, "team-a")
	_, err = runCLI(t, "apply", "-f", org, "--server", server, "--as", "nobody", "--users-file", users)
	require.ErrorContains(t, err, `user "nobody" not found`)
}
