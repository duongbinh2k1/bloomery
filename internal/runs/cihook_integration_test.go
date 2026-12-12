//go:build integration

package runs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/webhooksig"
)

const ciFixtures = `
kind: Project
metadata: {name: c, scope: unit/dev}
spec:
  repo: {provider: local, url: ./c}
  members: [mia]
  ci: {webhookSecretEnv: BLOOMERY_CI_C}
---
kind: Project
metadata: {name: unset, scope: unit/dev}
spec:
  repo: {provider: local, url: ./u}
  ci: {webhookSecretEnv: BLOOMERY_CI_UNSET}
---
kind: Workflow
metadata: {name: ci, scope: project/c}
spec:
  start: ci
  nodes:
    ci: {type: wait, signal: ci.pipeline.succeeded, failOn: [ci.pipeline.failed]}
`

const ciSecret = "0123456789abcdef-ci"

// ADR 0057: a CI outside the SCM posts a signed {ref, sha, status} to
// /hooks/ci/<project>; it becomes the ci.pipeline.* signal SCM providers
// send and resumes the run's wait node.
func TestDeliverCI(t *testing.T) {
	f := setup(t, WithSecrets(plugin.Host{Secrets: fakeSecrets{"BLOOMERY_CI_C": ciSecret}}))
	ctx := t.Context()
	dec := yaml.NewDecoder(strings.NewReader(ciFixtures))
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			break
		}
		doc["apiVersion"] = api.APIVersion
		obj, err := api.Parse(doc)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.NoError(t, err, obj.Ref())
	}
	v, err := f.svc.StartRun(ctx, "mia", "", "c", "ci", nil)
	require.NoError(t, err)
	f.settle(t)
	id, rowID, branch := v.State.Run.ID, v.Row.ID, v.Row.Branch

	result := func(status string) []byte {
		return []byte(`{"ref":"refs/heads/` + branch + `","sha":"` + sha40 + `","status":"` + status + `","url":"https://ci.example/1"}`)
	}
	sign := func(secret string, at time.Time, body []byte) string {
		return webhooksig.Sign([]byte(secret), at, body)
	}
	body := result("succeeded")
	now := time.Now()

	_, err = f.svc.DeliverCI(ctx, "nope", sign(ciSecret, now, body), body)
	require.ErrorIs(t, err, ErrUnknownHook, "unknown project")
	_, err = f.svc.DeliverCI(ctx, "p", sign(ciSecret, now, body), body)
	require.ErrorIs(t, err, ErrUnknownHook, "a project without spec.ci takes no CI results")
	_, err = f.svc.DeliverCI(ctx, "c", sign("another-secret-0123", now, body), body)
	require.ErrorIs(t, err, ErrHookUnauthenticated, "wrong secret")
	_, err = f.svc.DeliverCI(ctx, "c", "", body)
	require.ErrorIs(t, err, ErrHookUnauthenticated, "unsigned")
	_, err = f.svc.DeliverCI(ctx, "c", sign(ciSecret, now.Add(-webhooksig.Tolerance-time.Minute), body), body)
	require.ErrorIs(t, err, ErrHookUnauthenticated, "a signature older than the tolerance")
	_, err = f.svc.DeliverCI(ctx, "c", sign(ciSecret, now, body), result("failed"))
	require.ErrorIs(t, err, ErrHookUnauthenticated, "the signature covers the body")
	_, err = f.svc.DeliverCI(ctx, "unset", sign(ciSecret, now, body), body)
	require.ErrorIs(t, err, plugin.ErrSecretNotSet, "a secret the server lacks is its own error")
	require.NotErrorIs(t, err, ErrHookUnauthenticated)
	bad := []byte(`{"ref":"` + branch + `","sha":"abc","status":"succeeded"}`)
	_, err = f.svc.DeliverCI(ctx, "c", sign(ciSecret, now, bad), bad)
	require.Equal(t, resource.ReasonInvalid, code(err), "a signed but malformed result")

	sigs, err := f.st.Queries().ListSignals(ctx, rowID)
	require.NoError(t, err)
	require.Empty(t, sigs, "nothing was delivered so far")

	header := sign(ciSecret, now, body)
	res, err := f.svc.DeliverCI(ctx, "c", header, body)
	require.NoError(t, err)
	require.Len(t, res.Signals, 1)
	_, err = f.svc.DeliverCI(ctx, "c", header, body)
	require.ErrorIs(t, err, ErrDuplicateDelivery, "a replay inside the tolerance")
	_, err = f.svc.DeliverCI(ctx, "c", "v1=00,"+header, body)
	require.ErrorIs(t, err, ErrDuplicateDelivery, "a replay with an extra signature is still a replay")

	sigs, err = f.st.Queries().ListSignals(ctx, rowID)
	require.NoError(t, err)
	require.Len(t, sigs, 1)
	require.Equal(t, "ci.pipeline.succeeded", sigs[0].Name)
	require.Equal(t, "hook/ci", sigs[0].SentBy)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(sigs[0].Payload, &payload))
	require.Equal(t, map[string]any{"ref": branch, "sha": sha40, "status": "succeeded", "url": "https://ci.example/1"}, payload)

	f.settle(t)
	got, err := f.svc.GetRun(ctx, "mia", id)
	require.NoError(t, err)
	require.Equal(t, engine.RunSucceeded, got.State.Run.Status, "the CI result resumed the wait")

	// failOn: a failed result fails the wait at once.
	v, err = f.svc.StartRun(ctx, "mia", "", "c", "ci", nil)
	require.NoError(t, err)
	f.settle(t)
	branch = v.Row.Branch
	failed := result("failed")
	_, err = f.svc.DeliverCI(ctx, "c", sign(ciSecret, time.Now(), failed), failed)
	require.NoError(t, err)
	f.settle(t)
	got, err = f.svc.GetRun(ctx, "mia", v.State.Run.ID)
	require.NoError(t, err)
	require.Equal(t, engine.RunFailed, got.State.Run.Status)
}
