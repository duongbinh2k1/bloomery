//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

const starterMock = `nodes:
  implement:
    files:
      - {path: fix.txt, content: "fixed by {{node}}\n"}
  upgrade:
    files:
      - {path: docs/upgrades.md, content: "# Upgrades\n\n- none needed\n"}
`

// The starter pack (examples/starters, ADR 0031) runs as shipped: the
// example project adopts it, both workflows resolve from the pack, run
// through review and open a pull request.
func TestStarterPackEndToEnd(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	bare := e2eRepo(t, starterMock)

	dir := t.TempDir()
	pack, err := os.ReadFile("../../examples/starters/starter-pack.yaml")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "starter-pack.yaml"), pack, 0o600))
	project, err := os.ReadFile("../../examples/starters/my-project.yaml")
	require.NoError(t, err)
	require.Contains(t, string(project), "/path/to/your/repo")
	project = []byte(strings.Replace(string(project), "/path/to/your/repo", bare, 1))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "my-project.yaml"), project, 0o600))

	r.must("admin", "apply", "-f", dir)
	token := strings.Fields(r.must("admin", "runner-token", "create"))[0]
	startRunner(t, server, t.TempDir(), token)

	run := func(workflow string, inputs ...string) string {
		args := []string{"run", "start", "--project", "my-app", "--workflow", workflow, "-o", "json"}
		for _, in := range inputs {
			args = append(args, "--input", in)
		}
		var v runView
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", args...)), &v))
		r.waitFor(v.ID, "review", waitingReview(1))
		r.must("bob", "inbox", "approve", v.ID, "review")
		got := r.waitFor(v.ID, "end", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
		require.Equal(t, "succeeded", got.Status, "%+v", got)
		return v.ID
	}
	fix := run("fix-issue", "title=Greeting is misspelled", "details=It says helo.")
	upgrade := run("upgrade-deps")

	mrs, err := scmlocal.New(scmlocal.Config{}).ListMergeRequests(t.Context(), scm.RepoRef{Provider: "local", URL: bare})
	require.NoError(t, err)
	titles := map[string]string{}
	for _, mr := range mrs {
		titles[mr.SourceBranch] = mr.Title
	}
	branch := func(id string) string { return "bloomery/run-" + strings.ReplaceAll(id, "-", "")[:12] }
	require.Equal(t, map[string]string{branch(fix): "Greeting is misspelled", branch(upgrade): "Upgrade dependencies"}, titles)
	require.Equal(t, "fixed by implement", gitE(t, bare, "show", branch(fix)+":fix.txt"))
}
