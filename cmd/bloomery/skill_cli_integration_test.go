//go:build integration

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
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
	t.Setenv("BLOOMERY_SERVER", startServer(t))
	mustCLI(t, "apply", "-f", "../../examples/")

	dir := writeSkill(t, "api-standard", "# v1\n")
	out := mustCLI(t, "skill", "push", dir, "--scope", "org", "--version", "1.0.0")
	digest := regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindString(out)
	require.NotEmpty(t, digest, out)
	require.Contains(t, out, "Skill org/api-standard created")
	require.Contains(t, out, "(2 files)")

	got := mustCLI(t, "get", "Skill", "api-standard", "--scope", "org", "-o", "yaml")
	require.Contains(t, got, digest)
	require.Contains(t, got, "version: 1.0.0")

	require.Contains(t, mustCLI(t, "skill", "push", dir, "--scope", "org", "--version", "1.0.0"), "unchanged")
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
	_, err := runCLI(t, "apply", "-f", bad)
	require.ErrorContains(t, err, "skill bundle not found")

	noManifest := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(noManifest, "README.md"), []byte("x"), 0o644))
	_, err = runCLI(t, "skill", "push", noManifest, "--scope", "org")
	require.ErrorContains(t, err, "no SKILL.md")
}
