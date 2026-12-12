//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

const consistentMock = `nodes:
  design:
    files:
      - path: docs/design.md
        content: |
          # Cart and checkout

          ## Context

          Orders exist; carts and checkout do not.

          ## Shared pieces

          - shared/money.txt: the money type both stories use.

          ## Stories

          1. cart
          2. checkout
    outputs:
      stories:
        - {id: cart, title: "Add the cart"}
        - {id: checkout, title: "Add checkout"}
  foundation:
    files:
      - {path: shared/money.txt, content: "money\n"}
  stories[0]:
    files:
      - {path: cart/cart.txt, content: "cart uses shared money\n"}
  stories[1]:
    files:
      - {path: checkout/checkout.txt, content: "checkout uses shared money\n"}
  consolidate:
    files:
      - {path: docs/consolidated.md, content: "Nothing duplicated.\n"}
  survey:
    files:
      - path: docs/architecture-health.md
        content: |
          # Architecture health

          ## Summary

          Healthy.

          ## Findings

          None.

          ## Clean-ups

          None.
`

// The consistent-delivery pack (examples/packs/consistent-delivery, ADR
// 0053) runs as shipped: its rules bundle has the digest the pack pins,
// the skill every profile must load is pushed and approved, and both
// workflows run through their reviews to a pull request, with the pack's
// required checks after every agent task.
func TestConsistentDeliveryPackEndToEnd(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, consistentMock)
	const src = "../../examples/packs/consistent-delivery"

	pack, err := os.ReadFile(filepath.Join(src, "pack.yaml"))
	require.NoError(t, err)
	pin := regexp.MustCompile(`(?m)^  checkRules: \{digest: "(sha256:[0-9a-f]{64})"\}\n`)
	m := pin.FindStringSubmatch(string(pack))
	require.NotNil(t, m, "the pack pins its rules")
	require.Contains(t, r.must("admin", "check-rules", "push", filepath.Join(src, "rules")), m[1],
		"the rules shipped next to the pack have the digest it pins")
	// The process sandbox of this test cannot mount the rules read-only and
	// refuses tasks that have them (ADR 0050); the runner tests cover the
	// mount. Everything else runs as shipped.
	pack = []byte(pin.ReplaceAllString(string(pack), ""))

	project, err := os.ReadFile(filepath.Join(src, "project.yaml"))
	require.NoError(t, err)
	doc := strings.Replace(string(project), "/path/to/your/repo", bare, 1)
	commands := regexp.MustCompile(`(?s)  verify:\n    commands:\n.*?\n  schedules:`)
	require.Regexp(t, commands, doc)
	doc = commands.ReplaceAllString(doc, "  verify:\n    commands: {test: \"true\", lint: \"true\", duplication: \"true\"}\n  schedules:")

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pack.yaml"), pack, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "project.yaml"), []byte(doc), 0o600))
	r.must("admin", "apply", "-f", dir)
	r.must("admin", "skill", "push", filepath.Join(src, "skills", "reuse-first"), "--scope", "org", "--version", "1.0.0")
	r.must("carol", "skill", "approve", "reuse-first", "--scope", "org")
	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	start := func(workflow string, inputs ...string) string {
		args := []string{"run", "start", "--project", "shop", "--workflow", workflow, "-o", "json"}
		for _, in := range inputs {
			args = append(args, "--input", in)
		}
		var v runView
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", args...)), &v))
		return v.ID
	}
	at := func(key, status string) func(runView) bool {
		return func(v runView) bool { return v.node(key, 1) == status || v.Status == "failed" }
	}
	done := func(id string) {
		got := r.waitFor(id, "end", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
		require.Equal(t, "succeeded", got.Status, "%s", r.must("alice", "run", "get", id, "-o", "json"))
	}

	feature := start("deliver-feature", "feature=Cart and checkout")
	r.waitFor(feature, "design review", at("design-review", "waiting_approval"))
	r.must("carol", "inbox", "approve", feature, "design-review")
	got := r.waitFor(feature, "CI", at("ci", "waiting_signal"))
	require.NotEqual(t, "failed", got.Status, "%s", r.must("alice", "run", "get", feature, "-o", "json"))
	r.must("alice", "run", "signal", feature, "ci.pipeline.succeeded")
	r.waitFor(feature, "review", waitingReview(1))
	r.must("bob", "inbox", "approve", feature, "review")
	done(feature)

	health := start("architecture-health")
	r.waitFor(health, "review", waitingReview(1))
	r.must("carol", "inbox", "approve", health, "review")
	done(health)

	branch := func(id string) string { return "bloomery/run-" + strings.ReplaceAll(id, "-", "")[:12] }
	mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
	require.NoError(t, err)
	titles := map[string]string{}
	for _, mr := range mrs {
		titles[mr.SourceBranch] = mr.Title
	}
	require.Equal(t, map[string]string{branch(feature): "Cart and checkout", branch(health): "Architecture health"}, titles)
	files := gitE(t, bare, "ls-tree", "-r", "--name-only", branch(feature))
	for _, f := range []string{"docs/design.md", "shared/money.txt", "cart/cart.txt", "checkout/checkout.txt", "docs/consolidated.md"} {
		require.Contains(t, files, f, "design, foundation, both stories and the consolidation are on the branch")
	}

	var rv struct {
		Nodes []struct {
			Key  string `json:"key"`
			Type string `json:"type"`
		} `json:"nodes"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "get", feature, "-o", "json")), &rv))
	agents := 0
	for _, n := range rv.Nodes {
		if n.Type == "agent" {
			agents++
		}
	}
	require.Equal(t, 5, agents, "design, foundation, two stories and consolidate")
	token, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	arts, err := clientsFor(server, token).runs.ListArtifacts(t.Context(), connect.NewRequest(&bloomeryv1.ListArtifactsRequest{RunId: feature}))
	require.NoError(t, err)
	reports := 0
	for _, a := range arts.Msg.GetArtifacts() {
		if a.GetName() == "verify-report" {
			reports++
		}
	}
	require.Equal(t, agents+1, reports, "the pack's checks ran after every agent task and on the merged stories")
}
