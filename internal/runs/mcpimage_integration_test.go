//go:build integration

package runs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// TestMcpImageServers (ADR 0076): a stdio server run as an image must be
// pinned by digest; its review covers image, command, env and egress (a
// change to any needs a new approval); the JobSpec carries them, and never
// a credential.
func TestMcpImageServers(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	img := "ghcr.io/acme/mcp-github:1.2@sha256:" + strings.Repeat("ab", 32)
	parse := func(spec string) api.Object {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(`{"apiVersion":"`+api.APIVersion+`","kind":"McpServer","metadata":{"name":"gh","scope":"org"},"spec":`+spec+`}`), &m))
		obj, err := api.Parse(m)
		require.NoError(t, err)
		return obj
	}
	for spec, want := range map[string]string{
		`{"transport":"stdio","image":"ghcr.io/acme/mcp-github:1.2"}`:             "pinned by digest",
		`{"transport":"http","url":"https://x.example","image":"` + img + `"}`:    "for stdio servers run as images",
		`{"transport":"stdio","image":"` + img + `","env":{"BAD-NAME":"x"}}`:      "letters, digits and _",
		`{"transport":"stdio","image":"` + img + `","egress":["api.github.com"]}`: "host:port",
		`{"transport":"stdio","command":["x"],"egress":["api.github.com:443"]}`:   "run as images",
		`{"transport":"stdio","image":"` + img + `","toolPins":{"a":"nope"}}`:     "64 lowercase hex digits",
		`{"transport":"stdio","image":"` + img + `","url":"https://x.example"}`:   "has no URL",
	} {
		_, err := f.res.Apply(ctx, "bootstrap", parse(spec), false)
		require.ErrorContains(t, err, want, spec)
	}
	pin := strings.Repeat("c", 64)
	spec := `{"transport":"stdio","image":"` + img + `","command":["stdio"],"env":{"GITHUB_HOST":"github.com"},"egress":["api.github.com:443"],"toolPins":{"search":"` + pin + `"}}`
	_, err := f.res.Apply(ctx, "bootstrap", parse(spec), false)
	require.NoError(t, err)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","mcpServers":["gh"]}}`)
	_, err = f.res.ApproveMcpServer(ctx, "bootstrap", "org", "gh")
	require.Equal(t, resource.ReasonForbidden, code(err), "the author cannot approve")
	r1, err := f.res.ApproveMcpServer(ctx, "root", "org", "gh")
	require.NoError(t, err)

	for _, changed := range []string{
		strings.Replace(spec, strings.Repeat("ab", 32), strings.Repeat("cd", 32), 1),
		strings.Replace(spec, `["stdio"]`, `["stdio","--write"]`, 1),
		strings.Replace(spec, `"github.com"}`, `"evil.example"}`, 1),
		strings.Replace(spec, `api.github.com:443`, `evil.example:443`, 1),
	} {
		_, err = f.res.Apply(ctx, "bootstrap", parse(changed), false)
		require.NoError(t, err)
		_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
		require.ErrorContains(t, err, "pending approval of spec", changed)
	}
	_, err = f.res.Apply(ctx, "bootstrap", parse(spec), false)
	require.NoError(t, err)
	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err, "going back to the approved spec needs no new review")
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	var js map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &js))
	require.Equal(t, []any{map[string]any{"name": "gh", "transport": "stdio", "image": img, "command": []any{"stdio"},
		"env": map[string]any{"GITHUB_HOST": "github.com"}, "egress": []any{"api.github.com:443"},
		"toolPins": map[string]any{"search": pin}, "digest": r1.Digest}}, js["agent"].(map[string]any)["mcpServers"])
}
