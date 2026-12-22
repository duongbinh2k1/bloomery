//go:build integration

package resource

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

type env struct {
	svc *Service
	url string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	url := pgtest.Start(t)
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	clock := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	svc := NewService(st, Options{Now: func() time.Time { clock = clock.Add(time.Second); return clock }})
	return &env{svc: svc, url: url}
}

func obj(t *testing.T, y string) api.Object {
	t.Helper()
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(y), &doc))
	o, err := api.Parse(doc)
	require.NoError(t, err)
	return o
}

func (e *env) apply(t *testing.T, y string) (ApplyResult, error) {
	t.Helper()
	return e.svc.Apply(context.Background(), "alice", obj(t, y), false)
}

func (e *env) mustApply(t *testing.T, y string) ApplyResult {
	t.Helper()
	res, err := e.apply(t, y)
	require.NoError(t, err)
	return res
}

// requireReason asserts err is an admission rejection with reason and returns
// a copy of it (a value, so it is not mistaken for an unchecked error).
func requireReason(t *testing.T, err error, reason Reason) AdmissionError {
	t.Helper()
	var ae *AdmissionError
	require.ErrorAs(t, err, &ae, "got %v", err)
	require.Equal(t, reason, ae.Reason, ae.Error())
	return *ae
}

const (
	orgYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: acme}
spec: {displayName: ACME}`
	centerYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: dev-center, scope: org}
spec: {}`
	teamYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: team-a, scope: unit/dev-center}
spec: {}`
	projectYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: local, url: /tmp/core-gl}
  jobRoles: {BA: [alice], SA: [bob, carol], Dev: [dave], QA: [erin]}`
	orgPolicyYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: org-baseline, scope: org}
spec:
  mandatory: {agent: {maxTurns: 50}, evidence: {required: true}}
  defaults: {task: {timeoutMinutes: 30}}`
	centerPolicyYAML = `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center}
spec:
  mandatory: {agent: {maxTurns: 40}}
  defaults: {verify: {maxFixRounds: 3}}`
)

// seed applies org → center → team → project, the org and center policies,
// and the agent profiles and sandbox the DESIGN example workflow uses.
func (e *env) seed(t *testing.T) {
	t.Helper()
	for _, y := range []string{orgYAML, centerYAML, teamYAML, projectYAML, orgPolicyYAML, centerPolicyYAML} {
		e.mustApply(t, y)
	}
	for _, name := range []string{"ba-writer", "sa-designer", "dev-java"} {
		e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: AgentProfile
metadata: {name: `+name+`, scope: unit/dev-center}
spec: {harness: mock}`)
	}
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: SandboxTemplate
metadata: {name: java-integration, scope: org}
spec: {image: "maven:3.9"}`)
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: DataPlan
metadata: {name: core-gl-seed, scope: project/core-gl}
spec: {mode: seed}`)
}

func designWorkflowYAML(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/feature-delivery.yaml")
	require.NoError(t, err)
	return string(raw)
}

func TestApplyLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)

	res := e.mustApply(t, designWorkflowYAML(t))
	require.Equal(t, OperationCreated, res.Operation)
	require.EqualValues(t, 1, res.Stored.Generation)

	// Same content, different formatting: unchanged, no new generation.
	res = e.mustApply(t, centerPolicyYAML+"\n# comment\n")
	require.Equal(t, OperationUnchanged, res.Operation)
	require.EqualValues(t, 1, res.Stored.Generation)

	// A spec change bumps generation and keeps every revision.
	res = e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center, labels: {owner: platform}}
spec:
  mandatory: {agent: {maxTurns: 35}}`)
	require.Equal(t, OperationUpdated, res.Operation)
	require.EqualValues(t, 2, res.Stored.Generation)
	revs, err := e.svc.ListRevisions(ctx, api.KindPolicy, "unit/dev-center", "center-baseline")
	require.NoError(t, err)
	require.Len(t, revs, 2)
	require.EqualValues(t, 2, revs[0].Generation)
	require.Equal(t, map[string]string{"owner": "platform"}, revs[0].Labels)

	got, err := e.svc.Get(ctx, api.KindWorkflow, "project/core-gl", "feature-delivery")
	require.NoError(t, err)
	require.Equal(t, "feature-delivery", got.Object.Metadata.Name)

	items, more, err := e.svc.List(ctx, ListQuery{Kind: api.KindAgentProfile, PageSize: 2})
	require.NoError(t, err)
	require.True(t, more)
	require.Len(t, items, 2)
	last := items[1].Object
	items, more, err = e.svc.List(ctx, ListQuery{Kind: api.KindAgentProfile, PageSize: 2,
		After: [3]string{last.Kind, last.Metadata.Scope, last.Metadata.Name}})
	require.NoError(t, err)
	require.False(t, more)
	require.Len(t, items, 1)
	require.Equal(t, "sa-designer", items[0].Object.Metadata.Name)
}

// M1 DoD: a project policy raising agent.maxTurns above the unit is rejected,
// naming the field and the layers.
func TestProjectPolicyLooseningIsRejected(t *testing.T) {
	e := newEnv(t)
	e.seed(t)

	_, err := e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: core-gl, scope: project/core-gl}
spec:
  mandatory: {agent: {maxTurns: 60}}`)

	ae := requireReason(t, err, ReasonPolicyViolation)
	require.Len(t, ae.Violations, 1)
	v := ae.Violations[0]
	require.Equal(t, "agent.maxTurns", v.Field)
	require.Equal(t, "project/core-gl", v.Layer)
	require.Equal(t, "unit/dev-center", v.LimitLayer)
	require.ErrorContains(t, err, "agent.maxTurns: project/core-gl sets 60, looser than 40 set by unit/dev-center (ceiling)")

	// Tightening is fine.
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: core-gl, scope: project/core-gl}
spec:
  mandatory: {agent: {maxTurns: 20}}`)
}

func TestExplainPolicySources(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)
	e.mustApply(t, designWorkflowYAML(t))

	eff, err := e.svc.ExplainPolicy(ctx, "core-gl", "feature-delivery", "", "")
	require.NoError(t, err)
	require.Empty(t, eff.Violations)
	want := map[string]struct {
		value any
		layer string
	}{
		"agent.maxTurns":      {int64(40), "unit/dev-center"},
		"evidence.required":   {true, "org"},
		"task.timeoutMinutes": {int64(45), "workflow/feature-delivery"},
		"verify.maxFixRounds": {int64(3), "unit/dev-center"},
	}
	require.Len(t, eff.Explain, len(want))
	for field, w := range want {
		require.Equal(t, w.value, eff.Explain[field].Value, field)
		require.Equal(t, w.layer, eff.Explain[field].ValueLayer, field)
	}
	require.Equal(t, "unit/dev-center", eff.Explain["agent.maxTurns"].MandatoryLayer)

	_, err = e.svc.ExplainPolicy(ctx, "core-gl", "feature-delivery", "no-such-node", "")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.ExplainPolicy(ctx, "nope", "", "", "")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestUnboundedCycleIsRejected(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	_, err := e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: loop, scope: project/core-gl}
spec:
  start: write
  nodes:
    write: {type: agent, agent: ba-writer, prompt: hi, next: check}
    check: {type: gate, when: "true", then: done, else: write}
    done: {type: action, action: notify.slack}`)
	ae := requireReason(t, err, ReasonInvalid)
	require.Contains(t, ae.Error(), "unbounded cycle")
}

func TestAdmissionRejections(t *testing.T) {
	e := newEnv(t)

	_, err := e.apply(t, centerYAML)
	requireReason(t, err, ReasonReferenceNotFound) // no organization yet

	e.seed(t)
	tests := []struct {
		name   string
		yaml   string
		reason Reason
		want   string
	}{
		{"second organization", `
apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: other}
spec: {}`, ReasonConflict, `organization "acme" already exists`},
		{"missing parent unit", `
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: x, scope: unit/dev-center/nope}
spec: {}`, ReasonReferenceNotFound, `unit "unit/dev-center/nope" does not exist`},
		{"second policy in a scope", `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: another, scope: unit/dev-center}
spec: {}`, ReasonConflict, `already has policy "center-baseline"`},
		{"project name taken elsewhere", `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center}
spec: {repo: {provider: local, url: /x}}`, ReasonConflict, "project names are global"},
		{"missing agent profile", `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  start: a
  nodes:
    a: {type: agent, agent: ghost, prompt: hi}`, ReasonReferenceNotFound, `AgentProfile "ghost" is not visible`},
		{"missing pack", `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: local, url: /tmp/core-gl}
  packs: [{name: speckit, version: "^1"}]`, ReasonReferenceNotFound, `pack "speckit" is not visible`},
		{"workflow policy loosens the center", `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  policy: {mandatory: {agent: {maxTurns: 45}}}
  start: a
  nodes:
    a: {type: action, action: notify.slack}`, ReasonPolicyViolation, "workflow/wf sets 45"},
		{"node policy loosens the org", `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  start: a
  nodes:
    a: {type: action, action: notify.slack, policy: {mandatory: {evidence: {required: false}}}}`, ReasonPolicyViolation, "node/a sets false"},
		{"pack artifact schema refers outside itself", `
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: bad, scope: org}
spec:
  version: 1.0.0
  roles: [Dev]
  artifactTypes: [{name: api, path: api.yaml, schema: {jsonSchema: {$ref: "file:///etc/hosts"}}}]`, ReasonInvalid, "spec.artifactTypes[0].schema.jsonSchema"},
		{"foreach template policy loosens the org", `
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: wf, scope: project/core-gl}
spec:
  start: a
  nodes:
    a: {type: foreach, items: "[1]", template: {type: script, run: "true", policy: {mandatory: {evidence: {required: false}}}}}`, ReasonPolicyViolation, "node/a sets false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.apply(t, tt.yaml)
			requireReason(t, err, tt.reason)
			require.ErrorContains(t, err, tt.want)
		})
	}
}

func TestPacks(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.0
  roles: [PM, Architect, Dev]
  policy: {mandatory: {agent: {maxTurns: 45}}}`)

	project := func(version, mapping string) string {
		return `
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: local, url: /tmp/core-gl}
  jobRoles: {BA: [alice], SA: [bob], Dev: [dave]}
  packs: [{name: speckit, version: "` + version + `", roleMapping: ` + mapping + `}]`
	}

	_, err := e.apply(t, project("^2", "{}"))
	requireReason(t, err, ReasonInvalid)
	require.ErrorContains(t, err, `pack "speckit" is at version 1.2.0, which does not satisfy "^2"`)

	_, err = e.apply(t, project("^1.2", "{PM: BA, QA: Dev, Architect: Ops}"))
	ae := requireReason(t, err, ReasonInvalid)
	require.Len(t, ae.Problems, 2) // pack has no QA role; Ops is not a job role

	// The pack's maxTurns 45 is looser than the center's 40, and the project
	// brings the pack into its chain: rejected, attributed to the pack layer.
	_, err = e.apply(t, project("^1.2", "{PM: BA, Architect: SA}"))
	ae = requireReason(t, err, ReasonPolicyViolation)
	require.Equal(t, "pack/speckit", ae.Violations[0].Layer)

	e.mustApply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.1
  roles: [PM, Architect, Dev]
  policy: {mandatory: {agent: {maxTurns: 30}}}`)
	e.mustApply(t, project("^1.2", "{PM: BA, Architect: SA}"))
	eff, err := e.svc.ExplainPolicy(context.Background(), "core-gl", "", "", "")
	require.NoError(t, err)
	require.Equal(t, "pack/speckit", eff.Explain["agent.maxTurns"].ValueLayer)
}

func TestDeleteAndRevive(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)

	_, err := e.svc.Delete(ctx, "alice", api.KindUnit, "org", "dev-center")
	requireReason(t, err, ReasonConflict)
	_, err = e.svc.Delete(ctx, "alice", api.KindProject, "unit/dev-center/team-a", "core-gl")
	requireReason(t, err, ReasonConflict) // its DataPlan is still live

	_, err = e.svc.Delete(ctx, "alice", api.KindDataPlan, "project/core-gl", "core-gl-seed")
	require.NoError(t, err)
	_, err = e.svc.Delete(ctx, "alice", api.KindProject, "unit/dev-center/team-a", "core-gl")
	require.NoError(t, err)
	_, err = e.svc.Get(ctx, api.KindProject, "unit/dev-center/team-a", "core-gl")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = e.svc.Delete(ctx, "alice", api.KindProject, "unit/dev-center/team-a", "core-gl")
	require.ErrorIs(t, err, ErrNotFound)

	// The name is free again, and re-applying revives the row.
	res := e.mustApply(t, projectYAML)
	require.Equal(t, OperationUpdated, res.Operation)
	require.EqualValues(t, 2, res.Stored.Generation)
}

func TestDryRunWritesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)
	res, err := e.svc.Apply(ctx, "alice", obj(t, designWorkflowYAML(t)), true)
	require.NoError(t, err)
	require.True(t, res.DryRun)
	require.Equal(t, OperationCreated, res.Operation)
	_, err = e.svc.Get(ctx, api.KindWorkflow, "project/core-gl", "feature-delivery")
	require.ErrorIs(t, err, ErrNotFound)

	_, err = e.svc.Apply(ctx, "alice", obj(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: core-gl, scope: project/core-gl}
spec: {mandatory: {agent: {maxTurns: 60}}}`), true)
	requireReason(t, err, ReasonPolicyViolation)
}

// Every write leaves one audit entry and one outbox event, in a valid chain.
func TestAuditAndOutboxPerWrite(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.seed(t)                        // 11 writes
	e.mustApply(t, centerPolicyYAML) // unchanged: no entry
	_, err := e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: core-gl, scope: project/core-gl}
spec: {mandatory: {agent: {maxTurns: 60}}}`) // rejected: no entry
	require.Error(t, err)
	_, err = e.svc.Delete(ctx, "alice", api.KindDataPlan, "project/core-gl", "core-gl-seed")
	require.NoError(t, err)

	res, err := e.svc.AuditVerify(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 12, res.Entries)

	conn, err := pgx.Connect(ctx, e.url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	var applied, deleted int
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE event_type = 'dev.bloomery.resource.applied'),
		        count(*) FILTER (WHERE event_type = 'dev.bloomery.resource.deleted') FROM outbox`).Scan(&applied, &deleted))
	require.Equal(t, 11, applied)
	require.Equal(t, 1, deleted)
}

func TestConcurrentAppliesAreSerialized(t *testing.T) {
	e := newEnv(t)
	e.seed(t)
	const n = 10
	errs := make(chan error, n)
	for i := range n {
		go func() {
			_, err := e.apply(t, `
apiVersion: bloomery.dev/v1alpha1
kind: AgentProfile
metadata: {name: p`+string(rune('a'+i))+`, scope: org}
spec: {harness: mock}`)
			errs <- err
		}()
	}
	for range n {
		require.NoError(t, <-errs)
	}
	res, err := e.svc.AuditVerify(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 11+n, res.Entries)
	require.False(t, errors.Is(err, ErrNotFound))
}
