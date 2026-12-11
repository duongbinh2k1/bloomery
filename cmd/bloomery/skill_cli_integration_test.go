//go:build integration

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
)

func writeSkill(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: "+name+"\ndescription: How APIs are designed here.\n---\n"+body), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "scripts"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "scripts", "lint.sh"), []byte("#!/bin/sh\n"), 0o755))
	return dir
}

// TestSkillPush: a pushed skill becomes a Skill pinned to its bundle digest;
// pushing new content updates the digest; a Skill naming an unknown bundle
// is rejected at admission.
func TestSkillPush(t *testing.T) {
	url, usersFile := startServerWithUsers(t)
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", "../../examples/")

	dir := writeSkill(t, "api-standard", "# v1\n")
	out := mustCLI(t, "skill", "push", dir, "--scope", "org", "--version", "1.0.0")
	digest := regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindString(out)
	require.NotEmpty(t, digest, out)
	require.Contains(t, out, "Skill org/api-standard created")
	require.Contains(t, out, "(2 files, risk tier 1 scripts)")
	require.Regexp(t, `org\s+api-standard\s+1.0.0\s+1 scripts\s+pending\s+admin`, mustCLI(t, "skill", "list"))
	shown := mustCLI(t, "skill", "show", "api-standard", "--scope", "org")
	require.Contains(t, shown, digest)
	require.Regexp(t, `0755\s+10\s+1 scripts\s+scripts/lint.sh`, shown)
	require.Contains(t, mustCLI(t, "skill", "show", "api-standard", "--scope", "org", "--file", "SKILL.md"), "# v1")
	_, err := runCLI(t, "skill", "show", "api-standard", "--scope", "org", "--file", "nope")
	require.ErrorContains(t, err, `no file "nope"`)

	// Owners are kept across pushes; the pusher cannot approve.
	withOwners := filepath.Join(t.TempDir(), "skill.yaml")
	require.NoError(t, os.WriteFile(withOwners, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Skill
metadata: {name: api-standard, scope: org}
spec: {digest: "`+digest+`", version: 1.0.0, description: How APIs are designed here., owners: [alice]}
`), 0o644))
	mustCLI(t, "apply", "-f", withOwners)
	_, err = runCLI(t, "skill", "approve", "api-standard", "--scope", "org")
	require.ErrorContains(t, err, "another owner must approve it")
	alice, err := authn.TokenFor(usersFile, "alice")
	require.NoError(t, err)
	admin := os.Getenv(envToken)
	t.Setenv(envToken, alice)
	require.Contains(t, mustCLI(t, "skill", "approve", "api-standard", "--scope", "org"), "approved by alice")
	t.Setenv(envToken, admin)

	require.Contains(t, mustCLI(t, "skill", "push", dir, "--scope", "org", "--version", "1.0.0"), "unchanged")
	got := mustCLI(t, "get", "Skill", "api-standard", "--scope", "org", "-o", "yaml")
	require.Contains(t, got, digest)
	require.Contains(t, got, "version: 1.0.0")
	require.Contains(t, got, "alice", "push keeps the owners")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: api-standard\ndescription: How APIs are designed here.\n---\n# v2\n"), 0o644))
	out = mustCLI(t, "skill", "push", dir, "--scope", "org", "--version", "1.1.0")
	require.Contains(t, out, "updated")
	require.NotContains(t, out, digest, "new content, new digest")

	bad := filepath.Join(t.TempDir(), "skill.yaml")
	require.NoError(t, os.WriteFile(bad, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Skill
metadata: {name: ghost, scope: org}
spec: {digest: "sha256:`+"0000000000000000000000000000000000000000000000000000000000000000"+`"}
`), 0o644))
	_, err = runCLI(t, "apply", "-f", bad)
	require.ErrorContains(t, err, "skill bundle not found")

	noManifest := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(noManifest, "README.md"), []byte("x"), 0o644))
	_, err = runCLI(t, "skill", "push", noManifest, "--scope", "org")
	require.ErrorContains(t, err, "no SKILL.md")

	leaky := writeSkill(t, "leaky", "token: ghp_"+strings.Repeat("a", 36)+"\n")
	_, err = runCLI(t, "skill", "push", leaky, "--scope", "org")
	require.ErrorContains(t, err, "SKILL.md:5: GitHub token")
}

// TestMCPApprove (ADR 0027): an McpServer is pending until an owner other
// than its author approves it.
func TestMCPApprove(t *testing.T) {
	url, usersFile := startServerWithUsers(t)
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", "../../examples/")
	doc := filepath.Join(t.TempDir(), "mcp.yaml")
	require.NoError(t, os.WriteFile(doc, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: McpServer
metadata: {name: jira, scope: org}
spec: {transport: http, url: "https://jira.example/mcp", owners: [alice]}
`), 0o644))
	mustCLI(t, "apply", "-f", doc)
	require.Regexp(t, `org\s+jira\s+https://jira.example/mcp\s+any\s+pending\s+admin`, mustCLI(t, "mcp", "list"))
	_, err := runCLI(t, "mcp", "approve", "jira", "--scope", "org")
	require.ErrorContains(t, err, "another owner must approve it")

	alice, err := authn.TokenFor(usersFile, "alice")
	require.NoError(t, err)
	t.Setenv(envToken, alice)
	require.Regexp(t, `McpServer org/jira sha256:[0-9a-f]{64} approved by alice`, mustCLI(t, "mcp", "approve", "jira", "--scope", "org"))
	require.Regexp(t, `approved\s+admin\s+alice`, mustCLI(t, "mcp", "list", "--scope", "org"))
}
