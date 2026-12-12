//go:build integration

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/authn"
)

// TestFreshSandboxVerify (ADR 0051): with policy verify.freshSandbox, the
// checks run again on the task's commit in a new sandbox. An agent whose
// checks pass only because of a file its commit leaves out fails, and
// nothing is pushed; an honest change passes and its report says where
// the checks ran.
func TestFreshSandboxVerify(t *testing.T) {
	srvURL, users := startServerWith(t, nil)
	r := runner{t: t, server: srvURL, users: users}
	bare := e2eRepo(t, `nodes:
  cheat:
    commands:
      - "echo 'gen/' > .gitignore"
      - "mkdir -p gen && echo ok > gen/ok"
  honest:
    commands:
      - "mkdir -p gen && echo ok > gen/ok"
`)
	resources := e2eResources(t, bare)
	raw, err := os.ReadFile(resources)
	require.NoError(t, err)
	doc := strings.Replace(string(raw), "defaultBranch: main}", `defaultBranch: main, verify: {commands: {test: "test -f gen/ok"}}}`, 1)
	doc += `---
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: checks, scope: unit/dev}
spec:
  mandatory: {verify: {required: true, freshSandbox: true}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: cheat, scope: project/code}
spec: {start: cheat, nodes: {cheat: {type: agent, agent: coder, sandbox: box, prompt: "make test pass"}}}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: honest, scope: project/code}
spec: {start: honest, nodes: {honest: {type: agent, agent: coder, sandbox: box, prompt: "make test pass"}}}
`
	require.NoError(t, os.WriteFile(resources, []byte(doc), 0o600))
	r.must("admin", "apply", "-f", resources)
	startRunner(t, srvURL, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	run := func(wf string) runView {
		var v struct {
			ID string `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", wf, "-o", "json")), &v))
		return r.waitFor(v.ID, "the run to end", func(rv runView) bool { return rv.Status != "running" && rv.Status != "pending" })
	}
	token, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	c := clientsFor(srvURL, token)
	report := func(id string) map[string]any {
		arts, err := c.runs.ListArtifacts(t.Context(), connect.NewRequest(&bloomeryv1.ListArtifactsRequest{RunId: id}))
		require.NoError(t, err)
		for _, a := range arts.Msg.GetArtifacts() {
			if a.GetName() == "verify-report" {
				got, err := c.runs.GetArtifact(t.Context(), connect.NewRequest(&bloomeryv1.GetArtifactRequest{RunId: id, Id: a.GetId()}))
				require.NoError(t, err)
				var rep map[string]any
				require.NoError(t, json.Unmarshal(got.Msg.GetContent(), &rep))
				return rep
			}
		}
		t.Fatalf("run %s has no verify report", id)
		return nil
	}

	cheat := run("cheat")
	require.Equal(t, "failed", cheat.Status, "%s", r.must("alice", "run", "get", cheat.ID, "-o", "json"))
	require.Contains(t, r.must("alice", "run", "get", cheat.ID, "-o", "json"), "checks passed in the agent's sandbox but fail on")
	rep := report(cheat.ID)
	require.Equal(t, "failed", rep["result"])
	require.Equal(t, true, rep["freshSandbox"])
	heads := gitE(t, t.TempDir(), "ls-remote", "--heads", bare)
	require.Contains(t, heads, "refs/heads/main")
	require.NotContains(t, heads, "refs/heads/bloomery/", "the failing commit was never pushed")

	honest := run("honest")
	require.Equal(t, "succeeded", honest.Status, "%s", r.must("alice", "run", "get", honest.ID, "-o", "json"))
	rep = report(honest.ID)
	require.Equal(t, "passed", rep["result"])
	require.Equal(t, true, rep["freshSandbox"])
	require.Contains(t, gitE(t, t.TempDir(), "ls-remote", "--heads", bare), "refs/heads/bloomery/", "the checked commit was pushed")
}
