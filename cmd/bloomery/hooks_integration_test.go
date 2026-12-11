//go:build integration

package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

// hookSCM is a local repository provider that also accepts webhooks
// carrying X-Hook-Token. It takes the name gitlab, which the schema allows
// and no builtin uses until the GitLab plugin lands (M7).
type hookSCM struct{ *scmlocal.Provider }

func (hookSCM) Info() scm.Info { return scm.Info{Name: "gitlab"} }

func (hookSCM) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	if r.Header.Get("X-Hook-Token") != "hook-secret" {
		return scm.InboundEvent{}, errors.New("bad token")
	}
	var ev scm.InboundEvent
	err := json.NewDecoder(r.Body).Decode(&ev)
	return ev, err
}

func init() {
	scm.Builtins.Register("gitlab", func(plugin.Config) (scm.Provider, error) {
		return hookSCM{scmlocal.New(scmlocal.Config{})}, nil
	})
}

const hookFixtures = `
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
kind: Project
metadata: {name: shop, scope: unit/dev}
spec: {repo: {provider: gitlab, url: __REPO__}, members: [admin]}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: deploy, scope: project/shop}
spec:
  start: deployed
  nodes:
    deployed: {type: wait, signal: pipeline.succeeded, match: "signal.payload.env == 'prod'"}
`

// DESIGN §21: POST /hooks/<provider>/<project> → provider verification →
// a signal that wakes the run's wait node. No Bloomery token is needed.
func TestInboundHookSignalsRuns(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "shop.git")
	gitE(t, dir, "init", "--bare", "-b", "main", repo)
	work := filepath.Join(dir, "w")
	gitE(t, dir, "clone", repo, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("x"), 0o600))
	gitE(t, work, "add", ".")
	gitE(t, work, "commit", "-m", "init")
	gitE(t, work, "push", "origin", "HEAD:main")
	fixtures := filepath.Join(dir, "shop.yaml")
	require.NoError(t, os.WriteFile(fixtures, []byte(strings.ReplaceAll(hookFixtures, "__REPO__", repo)), 0o600))

	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.SCM = map[string]map[string]any{"local": {}, "gitlab": {}}
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)
	var started struct {
		ID     string `json:"id"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "start", "--project", "shop", "--workflow", "deploy", "-o", "json")), &started))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "waiting_signal")
	}, 20*time.Second, 50*time.Millisecond)

	post := func(path, token, body string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+path, strings.NewReader(body))
		require.NoError(t, err)
		if token != "" {
			req.Header.Set("X-Hook-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	staging := `{"Signal":"pipeline.succeeded","Branch":"` + started.Branch + `","Payload":{"env":"staging"}}`
	prod := `{"Signal":"pipeline.succeeded","Branch":"` + started.Branch + `","Payload":{"env":"prod"}}`
	require.Equal(t, http.StatusUnauthorized, post("/hooks/gitlab/shop", "wrong", prod), "the provider rejects a bad token")
	require.Equal(t, http.StatusNotFound, post("/hooks/gitlab/nope", "hook-secret", prod), "unknown project")
	require.Equal(t, http.StatusNotFound, post("/hooks/local/shop", "hook-secret", prod), "local sends no webhooks")
	require.Equal(t, http.StatusNotFound, post("/hooks/github/shop", "hook-secret", prod), "provider not configured")
	require.Equal(t, http.StatusBadRequest, post("/hooks/gitlab/shop", "hook-secret", `{"Branch":"x"}`), "no signal name")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret",
		`{"Signal":"pipeline.succeeded","Branch":"other","Payload":{"env":"prod"}}`), "another branch: accepted, no run")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", staging))
	time.Sleep(300 * time.Millisecond)
	require.Contains(t, mustCLI(t, "run", "get", started.ID), "waiting_signal", "staging does not match the wait node")
	require.Equal(t, http.StatusAccepted, post("/hooks/gitlab/shop", "hook-secret", prod))
	require.Eventually(t, func() bool {
		return strings.Contains(mustCLI(t, "run", "get", started.ID), "SUCCEEDED")
	}, 20*time.Second, 50*time.Millisecond, "the prod signal completes the run")
}
