//go:build integration

package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
)

// TestProtectedChangeReview: policy protects a lint config across the
// unit and sends changes to it to SA review instead of failing the task
// (ADR 0040). The unit also asks for a comment with every approval (ADR
// 0059), which the review of protected changes obeys like any other.
func TestProtectedChangeReview(t *testing.T) {
	srvURL, users := startServerWith(t, nil)
	r := runner{t: t, server: srvURL, users: users}
	bare := e2eRepo(t, `nodes:
  impl:
    commands:
      - "echo 'disable-all: true' > .golangci.yml"
      - echo done > notes.md
`)
	resources := e2eResources(t, bare)
	raw, err := os.ReadFile(resources)
	require.NoError(t, err)
	doc := strings.Replace(string(raw), "members: [alice]", "members: [alice, bob, carol], jobRoles: {SA: [bob, carol]}", 1)
	doc += `---
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: checks, scope: unit/dev}
spec:
  mandatory: {verify: {protectedPaths: [.golangci.yml], protectedReviewRoles: [SA]}, approval: {commentRequired: true}}
  defaults: {verify: {onProtectedChange: review}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: lint, scope: project/code}
spec:
  start: impl
  nodes:
    impl: {type: agent, agent: coder, sandbox: box, prompt: "make lint pass"}
`
	require.NoError(t, os.WriteFile(resources, []byte(doc), 0o600))
	r.must("admin", "apply", "-f", resources)
	startRunner(t, srvURL, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	start := func() string {
		var v struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(r.must("bob", "run", "start", "--project", "code", "--workflow", "lint", "-o", "json")), &v))
		rv := r.waitFor(v.ID, "review", func(rv runView) bool {
			return rv.Status != "running" && rv.Status != "pending" || len(rv.Nodes) == 1 && rv.Nodes[0].Status == "waiting_approval"
		})
		require.Equal(t, "running", rv.Status, "%s", r.must("alice", "run", "get", v.ID, "-o", "json"))
		return v.ID
	}

	id := start()
	token, err := authn.TokenFor(users, "carol")
	require.NoError(t, err)
	c := clientsFor(srvURL, token)
	arts, err := c.runs.ListArtifacts(t.Context(), connect.NewRequest(&bloomeryv1.ListArtifactsRequest{RunId: id}))
	require.NoError(t, err)
	var diffID string
	for _, a := range arts.Msg.GetArtifacts() {
		if a.GetName() == "protected-changes" {
			diffID = a.GetId()
		}
	}
	require.NotEmpty(t, diffID, "the runner uploaded the diff for reviewers")
	diff, err := c.runs.GetArtifact(t.Context(), connect.NewRequest(&bloomeryv1.GetArtifactRequest{RunId: id, Id: diffID}))
	require.NoError(t, err)
	require.Contains(t, string(diff.Msg.GetContent()), "+disable-all: true")
	require.NotContains(t, string(diff.Msg.GetContent()), "notes.md", "only the protected files")

	inbox := r.must("carol", "inbox", "list")
	require.Contains(t, inbox, "protected_change")
	require.Contains(t, inbox, "changed protected path(s): .golangci.yml")
	// The item lists what the decision is about, readable from the CLI.
	require.Contains(t, inbox, "Artifacts of run "+id)
	require.Contains(t, inbox, diffID+"  impl  ")
	require.Contains(t, r.must("carol", "run", "artifact", id, diffID), "+disable-all: true")
	items, err := c.inbox.ListInbox(t.Context(), connect.NewRequest(&bloomeryv1.ListInboxRequest{Project: "code"}))
	require.NoError(t, err)
	require.NotEmpty(t, items.Msg.GetItems())
	require.True(t, slices.ContainsFunc(items.Msg.GetItems()[0].GetArtifacts(), func(a *bloomeryv1.Artifact) bool {
		return a.GetId() == diffID && a.GetNodeKey() == "impl" && a.GetPath() != ""
	}))
	require.NotContains(t, r.must("alice", "inbox", "list"), id, "alice holds no reviewing role")

	_, err = r.as("bob", "inbox", "approve", id, "impl")
	require.ErrorContains(t, err, "separation of duties", "bob started the run: the agent worked for him")
	_, err = r.as("alice", "inbox", "approve", id, "impl")
	require.ErrorContains(t, err, "holds none of the job roles SA")

	_, err = r.as("carol", "inbox", "approve", id, "impl")
	require.ErrorContains(t, err, "policy approval.commentRequired: an approval of impl needs a comment")
	r.must("carol", "inbox", "approve", id, "impl", "--comment", "the linter change is intended")
	got := r.waitFor(id, "done", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "succeeded", got.Status, "%+v", got)
	branch := "bloomery/run-" + strings.ReplaceAll(id, "-", "")[:12]
	require.Equal(t, "disable-all: true", gitE(t, bare, "show", branch+":.golangci.yml"), "the reviewed change is on the run's branch")
	admin, err := authn.TokenFor(users, "admin")
	require.NoError(t, err)
	am, err := clientsFor(srvURL, admin).metrics.ApproverMetrics(t.Context(), connect.NewRequest(&bloomeryv1.ApproverMetricsRequest{Project: "code"}))
	require.NoError(t, err)
	require.Len(t, am.Msg.GetApprovers(), 1)
	require.Equal(t, "carol", am.Msg.GetApprovers()[0].GetUser())
	require.Equal(t, int64(1), am.Msg.GetApprovers()[0].GetDecideSeconds().GetSamples(), "the task node's wait for review was stamped")
	_, err = c.metrics.ApproverMetrics(t.Context(), connect.NewRequest(&bloomeryv1.ApproverMetricsRequest{Project: "code"}))
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "carol is no org-admin")

	id = start()
	r.must("carol", "inbox", "reject", id, "impl", "--comment", "fix the code, not the linter")
	got = r.waitFor(id, "done", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	require.Equal(t, "failed", got.Status)
	require.Equal(t, "protected_change_rejected", got.Error.Code)
}
