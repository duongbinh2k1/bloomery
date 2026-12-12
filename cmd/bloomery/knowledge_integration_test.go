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
	reserved := filepath.Join(t.TempDir(), "mcp.yaml")
	require.NoError(t, os.WriteFile(reserved, []byte("apiVersion: bloomery.dev/v1alpha1\nkind: McpServer\n"+
		"metadata: {name: bloomery-knowledge, scope: org}\nspec: {transport: http, url: https://mcp.example.com/mcp}\n"), 0o600))
	_, err := runCLI(t, "apply", "-f", reserved)
	require.ErrorContains(t, err, "the runner's builtin knowledge server")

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
	_, err = runCLI(t, "knowledge", "search", "--project", "billing", "--source", "vault-runbook", "credentials")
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

// ADR 0026 step B: an agent node's knowledge queries are resolved by the
// runner as the run's principal, written for the agent, never committed,
// and listed in the signed task attestation.
func TestAgentGetsPinnedKnowledge(t *testing.T) {
	handbook := filepath.Join(t.TempDir(), "handbook")
	require.NoError(t, os.MkdirAll(handbook, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(handbook, "payments.md"),
		[]byte("# Payments\n\n## Retries\n\nRetry a failed capture twice with exponential backoff.\n"), 0o600))
	srvURL, users := startServerWith(t, func(sc *serveConfig) {
		sc.Knowledge = server.KnowledgeConfig{Connectors: map[string]server.PluginConfig{
			"docs": {Plugin: "files", Config: map[string]any{"roots": map[string]any{"handbook": handbook}}}}}
		sc.KnowledgePoll = 20 * time.Millisecond
	})
	r := runner{t: t, server: srvURL, users: users}
	// The mock agent copies what it was given into the change, so the
	// test can read it from the pushed branch.
	bare := e2eRepo(t, "nodes:\n  impl:\n    commands: [\"cp .bloomery/knowledge.md read.md\"]\n")
	resources := e2eResources(t, bare)
	extra := `
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: handbook, scope: org}
spec: {connector: docs, config: {root: handbook}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: ask, scope: project/code}
spec:
  start: impl
  inputs: {topic: {type: string, required: true}}
  nodes:
    impl:
      type: agent
      agent: coder
      sandbox: box
      prompt: "fix the capture"
      context: {knowledge: [{query: "${{ inputs.topic }} capture", sources: [handbook], k: 2}]}
`
	f, err := os.OpenFile(resources, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(extra)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	r.must("admin", "apply", "-f", resources)
	require.Eventually(t, func() bool {
		out, err := r.as("alice", "knowledge", "search", "--project", "code", "-o", "json", "retry")
		return err == nil && strings.Contains(out, "payments.md")
	}, 15*time.Second, 50*time.Millisecond, "the handbook is indexed")
	startRunner(t, srvURL, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "ask",
		"--input", "topic=retry", "-o", "json")), &v))
	got := r.waitFor(v.ID, "done", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)

	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	read := gitE(t, bare, "show", branch+":read.md")
	require.Contains(t, read, "## Query: retry capture")
	require.Contains(t, read, "Source: handbook (org), document payments.md")
	require.Contains(t, read, "> Retry a failed capture twice with exponential backoff.")
	files := gitE(t, bare, "ls-tree", "-r", "--name-only", branch)
	require.NotContains(t, files, ".bloomery/knowledge.md", "the passages are never committed")

	var bundle struct {
		Attestations []struct {
			Kind     string `json:"kind"`
			Envelope struct {
				Payload []byte `json:"payload"`
			} `json:"envelope"`
		} `json:"attestations"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "evidence", "export", v.ID)), &bundle))
	var refs []map[string]any
	for _, a := range bundle.Attestations {
		var st struct {
			Predicate struct {
				Knowledge []map[string]any `json:"knowledge"`
			} `json:"predicate"`
		}
		require.NoError(t, json.Unmarshal(a.Envelope.Payload, &st))
		refs = append(refs, st.Predicate.Knowledge...)
	}
	require.Len(t, refs, 1)
	require.Equal(t, "handbook", refs[0]["source"])
	require.Equal(t, "payments.md", refs[0]["document"])
	require.True(t, strings.HasPrefix(refs[0]["digest"].(string), "sha256:"))
	require.Contains(t, r.must("alice", "evidence", "verify-run", v.ID), "valid")
}

// TestAgentProposesLessons (ADR 0026 step D): an agent's lessons wait for
// a person; once approved, the lessons sources of their scope serve them
// to searches, and withdrawing one removes it.
func TestAgentProposesLessons(t *testing.T) {
	srvURL, users := startServerWith(t, func(sc *serveConfig) { sc.KnowledgePoll = 20 * time.Millisecond })
	r := runner{t: t, server: srvURL, users: users}
	bare := e2eRepo(t, `nodes:
  impl:
    commands:
      - |
        mkdir -p .bloomery
        cat > .bloomery/lessons.json <<'JSON'
        [{"title": "Seed after migrating", "body": "The seed job needs the latest schema."},
         {"title": "Ledger is append-only", "body": "Never UPDATE ledger rows; append a reversal.", "appliesTo": "unit"}]
        JSON
        echo learned > notes.md
  use:
    commands:
      - cp .bloomery/knowledge.md seen.md
`)
	resources := e2eResources(t, bare)
	raw, err := os.ReadFile(resources)
	require.NoError(t, err)
	doc := strings.Replace(string(raw), "metadata: {name: dev, scope: org}\nspec: {}", "metadata: {name: dev, scope: org}\nspec: {admins: [bob]}", 1)
	doc = strings.Replace(doc, "members: [alice]", "members: [alice, bob], owners: [carol]", 1)
	doc += `---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: lessons, scope: unit/dev}
spec: {connector: lessons}
---
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: code-lessons, scope: project/code}
spec: {connector: lessons}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: learn, scope: project/code}
spec:
  start: impl
  nodes:
    impl: {type: agent, agent: coder, sandbox: box, prompt: "fix the seed job", lessons: {max: 2, appliesTo: [project, unit]}}
`
	require.NoError(t, os.WriteFile(resources, []byte(doc), 0o600))
	r.must("admin", "apply", "-f", resources)
	startRunner(t, srvURL, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	var v struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("bob", "run", "start", "--project", "code", "--workflow", "learn", "-o", "json")), &v))
	got := r.waitFor(v.ID, "done", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)
	branch := "bloomery/run-" + strings.ReplaceAll(v.ID, "-", "")[:12]
	require.NotContains(t, gitE(t, bare, "ls-tree", "-r", "--name-only", branch), ".bloomery/lessons.json", "never committed")

	type lesson struct {
		ID, Scope, Title, State, ProposedBy string
		CanDecide                           bool
	}
	list := func(as string, args ...string) map[string]lesson {
		var resp struct{ Lessons []lesson }
		require.NoError(t, json.Unmarshal([]byte(r.must(as, append([]string{"lesson", "list", "-o", "json"}, args...)...)), &resp))
		out := map[string]lesson{}
		for _, l := range resp.Lessons {
			out[l.Title] = l
		}
		return out
	}
	seed, ledger := "Seed after migrating", "Ledger is append-only"
	all := list("alice", "--state", "pending")
	require.Len(t, all, 2, "project members see their project's lessons")
	require.Equal(t, "project/code", all[seed].Scope)
	require.Equal(t, "unit/dev", all[ledger].Scope)
	require.Equal(t, "bob", all[seed].ProposedBy)
	require.False(t, all[seed].CanDecide, "members may not decide")

	byBob := list("bob")
	require.True(t, byBob[seed].CanDecide, "a unit admin may decide a project lesson of their own run")
	require.False(t, byBob[ledger].CanDecide, "but not one shared with the unit")
	_, err = r.as("bob", "lesson", "approve", all[ledger].ID)
	require.ErrorContains(t, err, "another owner of unit/dev must decide")
	require.False(t, list("carol")[ledger].CanDecide, "a project owner may not decide for the unit")

	require.Contains(t, r.must("carol", "lesson", "approve", all[seed].ID, "--comment", "true"), "approved by carol")
	require.Contains(t, r.must("admin", "lesson", "approve", all[ledger].ID), "approved by admin")
	require.Contains(t, r.must("admin", "lesson", "approve", all[ledger].ID), "approved by admin", "approving again changes nothing")
	search := func(q string) string {
		out, err := r.as("alice", "knowledge", "search", "--project", "code", "-o", "json", q)
		require.NoError(t, err)
		return out
	}
	require.Eventually(t, func() bool {
		return strings.Contains(search("append reversal"), "lesson-"+all[ledger].ID) && strings.Contains(search("seed schema"), "code-lessons")
	}, 15*time.Second, 50*time.Millisecond, "approved lessons are served by the lessons sources of their scope")
	require.Contains(t, r.must("alice", "lesson", "show", all[ledger].ID), "Decided:  approved by admin")

	require.Contains(t, r.must("admin", "lesson", "reject", all[ledger].ID, "--comment", "outdated"), "rejected by admin")
	require.Eventually(t, func() bool { return !strings.Contains(search("append reversal"), "lesson-") },
		15*time.Second, 50*time.Millisecond, "a withdrawn lesson is no longer served")
	_, err = r.as("admin", "lesson", "approve", all[ledger].ID)
	require.ErrorContains(t, err, "was rejected")

	// ADR 0052: with policy knowledge.required, every agent task gets the
	// approved lessons whole, without asking for them.
	extra := filepath.Join(t.TempDir(), "required.yaml")
	require.NoError(t, os.WriteFile(extra, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: lessons, scope: unit/dev}
spec:
  mandatory: {knowledge: {required: [lessons, code-lessons]}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: use, scope: project/code}
spec:
  start: use
  nodes:
    use: {type: agent, agent: coder, sandbox: box, prompt: "seed the demo data"}
`), 0o600))
	r.must("admin", "apply", "-f", extra)
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "use", "-o", "json")), &v))
	got = r.waitFor(v.ID, "done", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)
	seen := gitE(t, bare, "show", "bloomery/run-"+strings.ReplaceAll(v.ID, "-", "")[:12]+":seen.md")
	require.Contains(t, seen, "## Every document of code-lessons, lessons")
	require.Contains(t, seen, "Seed after migrating", "the approved project lesson")
	require.Contains(t, seen, "Lesson from project code", "quoted with where it comes from")
	require.NotContains(t, seen, ledger, "a withdrawn lesson is not")
}
