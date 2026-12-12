//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/server"
)

const knowledgeFixtures = `
apiVersion: bloomery.dev/v1alpha1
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
kind: Unit
metadata: {name: payments, scope: unit/dev}
spec: {}
---
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: knowledge, scope: unit/dev}
spec:
  mandatory: {knowledge: {maxClassification: confidential}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: billing, scope: unit/dev/payments}
spec: {repo: {provider: local, url: file:///nonexistent}, members: [admin, alice]}
---
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: search, scope: unit/dev}
spec: {repo: {provider: local, url: file:///nonexistent}, members: [admin]}
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: handbook, scope: org}
spec: {connector: docs, config: {root: handbook}, description: Engineering handbook}
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: vault-runbook, scope: unit/dev/payments}
spec: {connector: docs, config: {root: runbooks}, classification: restricted}
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: team-notes, scope: project/billing}
spec: {connector: docs, config: {root: notes, paths: ["**/*.txt"]}}
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: search-adrs, scope: project/search}
spec: {connector: docs, config: {root: adrs}, sharedWith: [project/billing]}
`

// ADR 0026 step A: sources are read by their connector and searched with
// the project's permissions: scope visibility, sharedWith, and policy.
func TestKnowledgeSourcesAreSearchedWithProjectPermissions(t *testing.T) {
	roots := t.TempDir()
	write := func(root, name, text string) {
		t.Helper()
		p := filepath.Join(roots, root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(text), 0o600))
	}
	write("handbook", "payments.md", "# Payments\n\n## Retries\n\nRetry a failed capture twice with exponential backoff.\n")
	write("handbook", "onboarding.md", "# Onboarding\n\nAsk for laptop access on day one.\n")
	write("runbooks", "vault.md", "# Vault\n\nRotate the payment gateway credentials every quarter.\n")
	write("notes", "standup.txt", "Totals rounding: use banker's rounding for invoices.\n")
	write("adrs", "0001.md", "# Use idempotency keys\n\nEvery payment request carries an idempotency key.\n")
	rootCfg := map[string]any{}
	for _, r := range []string{"handbook", "runbooks", "notes", "adrs"} {
		rootCfg[r] = filepath.Join(roots, r)
	}
	url, users := startServerWith(t, func(sc *serveConfig) {
		sc.Knowledge = server.KnowledgeConfig{Connectors: map[string]server.PluginConfig{"docs": {Plugin: "files", Config: map[string]any{"roots": rootCfg}}}}
		sc.KnowledgePoll = 20 * time.Millisecond
	})
	t.Setenv("BLOOMERY_SERVER", url)
	fixtures := filepath.Join(t.TempDir(), "k.yaml")
	require.NoError(t, os.WriteFile(fixtures, []byte(knowledgeFixtures), 0o600))
	mustCLI(t, "apply", "-f", fixtures)

	bad := func(spec string) string {
		f := filepath.Join(t.TempDir(), "bad.yaml")
		require.NoError(t, os.WriteFile(f, []byte("apiVersion: bloomery.dev/v1alpha1\nkind: KnowledgeSource\nmetadata: {name: bad, scope: org}\nspec: "+spec+"\n"), 0o600))
		_, err := runCLI(t, "apply", "-f", f)
		require.Error(t, err, spec)
		return err.Error()
	}
	require.Contains(t, bad("{connector: wiki}"), `knowledge connector "wiki" is not configured`)
	require.Contains(t, bad("{connector: docs, config: {root: etc}}"), `root "etc" is not configured on the server`)
	require.Contains(t, bad("{connector: docs, config: {root: notes}, sync: {every: 1m}}"), "at least 5m0s")

	search := func(project, query string, extra ...string) []map[string]any {
		t.Helper()
		out := mustCLI(t, append([]string{"knowledge", "search", "--project", project, "-o", "json", query}, extra...)...)
		var res struct{ Passages []map[string]any }
		require.NoError(t, json.Unmarshal([]byte(out), &res), out)
		return res.Passages
	}
	require.Eventually(t, func() bool { return len(search("billing", "retry capture")) > 0 }, 15*time.Second, 50*time.Millisecond,
		"the sync loop indexes the handbook")
	got := search("billing", "retry capture")[0]
	require.Equal(t, "handbook", got["source"])
	require.Equal(t, "payments.md", got["documentId"])
	require.Equal(t, "Payments › Retries", got["heading"])
	require.Contains(t, got["text"], "exponential backoff")
	require.True(t, strings.HasPrefix(got["digest"].(string), "sha256:"))

	require.Eventually(t, func() bool { return len(search("billing", "idempotency")) > 0 }, 15*time.Second, 50*time.Millisecond)
	require.Equal(t, "search-adrs", search("billing", "idempotency")[0]["source"], "shared with billing")
	require.Eventually(t, func() bool { return len(search("billing", "banker's rounding")) > 0 }, 15*time.Second, 50*time.Millisecond)
	require.Empty(t, search("search", "banker's rounding"), "a project's own source is not visible to another project")
	require.Empty(t, search("billing", "rotate gateway credentials"), "restricted is above the unit's maxClassification")

	list := mustCLI(t, "knowledge", "list", "--project", "billing")
	require.Contains(t, list, "no: classified restricted, above policy knowledge.maxClassification confidential")
	require.Contains(t, list, "project/search (shared)")
	_, err := runCLI(t, "knowledge", "search", "--project", "billing", "--source", "vault-runbook", "credentials")
	require.ErrorContains(t, err, `may not read knowledge source "vault-runbook"`)

	_, err = runCLI(t, "knowledge", "search", "--project", "billing", "retries", "--as", "bob", "--users-file", users)
	require.ErrorContains(t, err, "may not read knowledge for billing", "bob may not start runs in billing")
	require.NotEmpty(t, mustCLI(t, "knowledge", "search", "--project", "billing", "retries", "--as", "alice", "--users-file", users))

	require.NoError(t, os.Remove(filepath.Join(roots, "handbook", "onboarding.md")))
	write("handbook", "payments.md", "# Payments\n\n## Refunds\n\nRefund within thirty days.\n")
	mustCLI(t, "knowledge", "sync", "handbook", "--scope", "org")
	require.Eventually(t, func() bool { return len(search("billing", "thirty days")) > 0 }, 15*time.Second, 50*time.Millisecond,
		"a requested sync reads the change")
	require.Empty(t, search("billing", "exponential backoff"), "the old text is gone")
	require.Empty(t, search("billing", "laptop"), "a removed document is gone")

	mustCLI(t, "delete", "KnowledgeSource", "team-notes", "--scope", "project/billing")
	require.Eventually(t, func() bool { return len(search("billing", "banker's rounding")) == 0 }, 15*time.Second, 50*time.Millisecond,
		"a deleted source is no longer searched")
}
