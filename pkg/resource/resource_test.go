package resource

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func doc(t *testing.T, y string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(y), &m))
	return m
}

func TestParseValidKinds(t *testing.T) {
	tests := map[string]string{
		"organization": `
apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: acme}
spec: {displayName: ACME}`,
		"nested unit": `
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: team-a, scope: unit/dev-center}
spec: {}`,
		"project": `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center}
spec:
  repo: {provider: gitlab, url: https://gitlab.example/core.git}
  jobRoles: {BA: [alice], Dev: [bob]}
  packs: [{name: speckit, version: "^1.2", roleMapping: {PM: BA}}]
  ci: {webhookSecretEnv: BLOOMERY_CI_CORE_GL}`,
		"policy": `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 40}}
  defaults: {task: {timeoutMinutes: 30}}`,
		"workflow with foreach template": `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  start: build
  nodes:
    build:
      type: foreach
      items: inputs.stories
      template: {type: agent, agent: dev, prompt: hi}`,
		"webhook": `
apiVersion: bloomery.dev/v1alpha1
kind: Webhook
metadata: {name: hook, scope: org}
spec: {url: "https://example.com/h", events: [dev.bloomery.run.completed], secretRef: s}`,
	}
	for name, y := range tests {
		t.Run(name, func(t *testing.T) {
			obj, err := Parse(doc(t, y))
			require.NoError(t, err)
			require.NotEmpty(t, obj.Spec)
		})
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name, doc, want string
	}{
		{
			name: "unknown kind",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Thing\nmetadata: {name: x}\nspec: {}",
			want: `unknown kind "Thing"`,
		},
		{
			name: "wrong apiVersion",
			doc:  "apiVersion: v2\nkind: Unit\nmetadata: {name: x, scope: org}\nspec: {}",
			want: "/apiVersion",
		},
		{
			name: "unknown spec field",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: x, scope: org}\nspec: {colour: red}",
			want: "colour",
		},
		{
			name: "missing required field",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Project\nmetadata: {name: p, scope: unit/u}\nspec: {}",
			want: "/spec",
		},
		{
			name: "bad enum",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Project\nmetadata: {name: p, scope: unit/u}\nspec: {repo: {provider: svn, url: x}}",
			want: "/spec/repo/provider",
		},
		{
			name: "CI secret outside the CI prefix",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Project\nmetadata: {name: p, scope: unit/u}\nspec: {repo: {provider: local, url: x}, ci: {webhookSecretEnv: GITLAB_WEBHOOK_SECRET}}",
			want: "/spec/ci/webhookSecretEnv",
		},
		{
			name: "CI without a secret",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Project\nmetadata: {name: p, scope: unit/u}\nspec: {repo: {provider: local, url: x}, ci: {}}",
			want: "/spec/ci",
		},
		{
			name: "invalid name",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: Bad_Name, scope: org}\nspec: {}",
			want: "/metadata/name",
		},
		{
			name: "scope type not allowed for kind",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Project\nmetadata: {name: p, scope: org}\nspec: {repo: {provider: local, url: x}}",
			want: "scope type org is not allowed for Project (allowed: unit)",
		},
		{
			name: "organization with a scope",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Organization\nmetadata: {name: acme, scope: org}\nspec: {}",
			want: "scope type org is not allowed for Organization",
		},
		{
			name: "malformed scope",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Unit\nmetadata: {name: x, scope: team/a}\nspec: {}",
			want: `invalid scope "team/a"`,
		},
		{
			name: "bad node type",
			doc:  "apiVersion: bloomery.dev/v1alpha1\nkind: Workflow\nmetadata: {name: w, scope: project/p}\nspec: {start: a, nodes: {a: {type: teleport}}}",
			want: "/spec/nodes/a/type",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(doc(t, tt.doc))
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestSchemaForEveryKindIsValidJSON(t *testing.T) {
	for _, kind := range Kinds() {
		raw, err := Schema(kind)
		require.NoError(t, err, kind)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m), kind)
		require.Equal(t, kind, m["title"])
	}
	_, err := Schema("Nope")
	require.Error(t, err)
}

func TestParseScope(t *testing.T) {
	tests := []struct {
		in      string
		want    Scope
		wantErr bool
	}{
		{"", Scope{Type: ScopeNone}, false},
		{"org", Scope{Type: ScopeOrg}, false},
		{"unit/a", Scope{Type: ScopeUnit, UnitPath: []string{"a"}}, false},
		{"unit/a/b", Scope{Type: ScopeUnit, UnitPath: []string{"a", "b"}}, false},
		{"project/core", Scope{Type: ScopeProject, Project: "core"}, false},
		{"unit/", Scope{}, true},
		{"unit/a//b", Scope{}, true},
		{"project/Core", Scope{}, true},
		{"orgs", Scope{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseScope(tt.in)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
			require.Equal(t, tt.in, got.String())
		})
	}
}

func TestSortForApply(t *testing.T) {
	objs := []Object{
		{Kind: KindWorkflow, Metadata: Metadata{Name: "w", Scope: "project/p"}},
		{Kind: KindUnit, Metadata: Metadata{Name: "team", Scope: "unit/center"}},
		{Kind: KindPolicy, Metadata: Metadata{Name: "pol", Scope: "org"}},
		{Kind: KindProject, Metadata: Metadata{Name: "p", Scope: "unit/center/team"}},
		{Kind: KindUnit, Metadata: Metadata{Name: "center", Scope: "org"}},
		{Kind: KindOrganization, Metadata: Metadata{Name: "acme"}},
	}
	SortForApply(objs)
	var got []string
	for _, o := range objs {
		got = append(got, o.Ref())
	}
	require.Equal(t, []string{
		"Organization acme",
		"Unit org/center",
		"Unit unit/center/team",
		"Project unit/center/team/p",
		"Policy org/pol",
		"Workflow project/p/w",
	}, got)
}
