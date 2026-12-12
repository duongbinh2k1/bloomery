//go:build integration

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCheckRulesPush (ADR 0050): pushed rules can be pinned in a Pack; a
// Pack naming rules the server never received is rejected at admission.
func TestCheckRulesPush(t *testing.T) {
	url, _ := startServerWithUsers(t)
	t.Setenv("BLOOMERY_SERVER", url)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "golangci.yml"), []byte("linters: {enable: [dupl]}\n"), 0o644))
	out := mustCLI(t, "check-rules", "push", dir)
	digest := regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindString(out)
	require.NotEmpty(t, digest, out)

	pack := func(d string) string {
		p := filepath.Join(t.TempDir(), "pack.yaml")
		require.NoError(t, os.WriteFile(p, []byte("apiVersion: bloomery.dev/v1alpha1\nkind: Pack\nmetadata: {name: go-service, scope: org}\n"+
			"spec: {version: 1.0.0, checkRules: {digest: \""+d+"\"}}\n"), 0o644))
		return p
	}
	mustCLI(t, "apply", "-f", "../../examples/getting-started.yaml")
	require.Contains(t, mustCLI(t, "apply", "-f", pack(digest)), "Pack org/go-service")
	unknown := "sha256:" + strings.Repeat("0", 64)
	require.NotEqual(t, digest, unknown)
	_, err := runCLI(t, "apply", "-f", pack(unknown))
	require.ErrorContains(t, err, "bloomery check-rules push", "rules the server never received")
}

// TestHoldoutPush (ADR 0058): a pushed holdout can be pinned in a Pack
// with its command; one the server never received is rejected.
func TestHoldoutPush(t *testing.T) {
	url, _ := startServerWithUsers(t)
	t.Setenv("BLOOMERY_SERVER", url)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "run.sh"), []byte("go test ./hidden/...\n"), 0o644))
	out := mustCLI(t, "holdout", "push", dir)
	digest := regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindString(out)
	require.NotEmpty(t, digest, out)

	pack := func(d string) string {
		p := filepath.Join(t.TempDir(), "pack.yaml")
		require.NoError(t, os.WriteFile(p, []byte("apiVersion: bloomery.dev/v1alpha1\nkind: Pack\nmetadata: {name: qa, scope: org}\n"+
			"spec: {version: 1.0.0, holdout: {digest: \""+d+"\", run: \"sh $BLOOMERY_HOLDOUT/run.sh\"}}\n"), 0o644))
		return p
	}
	mustCLI(t, "apply", "-f", "../../examples/getting-started.yaml")
	require.Contains(t, mustCLI(t, "apply", "-f", pack(digest)), "Pack org/qa")
	_, err := runCLI(t, "apply", "-f", pack("sha256:"+strings.Repeat("0", 64)))
	require.ErrorContains(t, err, "bloomery holdout push")
}
