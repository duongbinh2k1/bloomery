//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/authn"
)

// TestBaseSecretScan (ADR 0054): a secret already in the repository is
// reported before the agent starts. By default the run goes on and the
// attestation records the warning; policy scan.onBaseSecret: fail stops
// the task before the agent reads it.
func TestBaseSecretScan(t *testing.T) {
	server, users := startServerWithUsers(t)
	r := runner{t: t, server: server, users: users}
	// Built at run time so no token-shaped string sits in the source.
	tok := "gh" + "p_" + strings.Repeat("aB3dE5fG7h", 4)[:36]
	bare := e2eRepo(t, "nodes:\n  impl:\n    files:\n      - {path: docs/notes.md, content: \"# notes\\n\"}\n")
	w := filepath.Join(t.TempDir(), "w")
	gitE(t, filepath.Dir(w), "clone", bare, w)
	require.NoError(t, os.WriteFile(filepath.Join(w, "deploy.sh"), []byte("export GITHUB_TOKEN="+tok+"\n"), 0o600))
	gitE(t, w, "add", ".")
	gitE(t, w, "commit", "-m", "leak")
	gitE(t, w, "push", "origin", "HEAD:main")
	r.must("admin", "apply", "-f", e2eResources(t, bare))
	startRunner(t, server, t.TempDir(), strings.Fields(r.must("admin", "runner-token", "create"))[0])

	start := func() runView {
		var v runView
		require.NoError(t, json.Unmarshal([]byte(r.must("alice", "run", "start", "--project", "code", "--workflow", "build", "-o", "json")), &v))
		return r.waitFor(v.ID, "end", func(rv runView) bool { return rv.Status == "succeeded" || rv.Status == "failed" })
	}

	alice, err := authn.TokenFor(users, "alice")
	require.NoError(t, err)
	taskError := func(id string) map[string]any {
		status, tl := newAuthClient(t, server).call("bloomery.v1.RunService/ListTasks", `{"runId":"`+id+`"}`,
			map[string]string{"Authorization": "Bearer " + alice})
		require.Equal(t, http.StatusOK, status, tl)
		e, _ := tl["tasks"].([]any)[0].(map[string]any)["error"].(map[string]any)
		return e
	}

	got := start()
	require.Equal(t, "succeeded", got.Status, "%v", taskError(got.ID))
	var bundle struct {
		Attestations []struct {
			Envelope struct {
				Payload []byte `json:"payload"`
			} `json:"envelope"`
		} `json:"attestations"`
	}
	export := r.must("alice", "evidence", "export", got.ID)
	require.NotContains(t, export, tok)
	require.NoError(t, json.Unmarshal([]byte(export), &bundle))
	var scans []map[string]any
	for _, a := range bundle.Attestations {
		var st struct {
			Predicate struct {
				BaseSecretScan map[string]any `json:"baseSecretScan"`
			} `json:"predicate"`
		}
		require.NoError(t, json.Unmarshal(a.Envelope.Payload, &st))
		if st.Predicate.BaseSecretScan != nil {
			scans = append(scans, st.Predicate.BaseSecretScan)
		}
	}
	require.Len(t, scans, 1)
	require.Equal(t, "warned", scans[0]["result"])
	require.InDelta(t, 1, scans[0]["findings"], 0)

	p := filepath.Join(t.TempDir(), "policy.yaml")
	require.NoError(t, os.WriteFile(p, []byte(`apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: base-scan, scope: unit/dev}
spec:
  mandatory:
    scan: {onBaseSecret: fail}
`), 0o600))
	r.must("admin", "apply", "-f", p)
	got = start()
	require.Equal(t, "failed", got.Status)
	e := taskError(got.ID)
	require.Equal(t, "base_secret_detected", e["code"], "%v", e)
	require.Contains(t, e["message"], "deploy.sh:1")
	require.NotContains(t, e["message"], tok)
}
