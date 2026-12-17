//go:build integration

package runs

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gowebpki/jcs"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
	scmlocal "github.com/duongbinh2k1/bloomery/plugins/scm-local"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// bareRepo creates a bare repository with one commit on main.
func bareRepo(t *testing.T) (string, string) {
	dir := t.TempDir()
	bare := filepath.Join(dir, "code.git")
	gitRun(t, dir, "init", "--bare", "-b", "main", bare)
	work := filepath.Join(dir, "w")
	gitRun(t, dir, "clone", bare, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("hi"), 0o644))
	gitRun(t, work, "add", ".")
	gitRun(t, work, "commit", "-m", "init")
	gitRun(t, work, "push", "origin", "HEAD:main")
	return bare, gitRun(t, work, "rev-parse", "HEAD")
}

func apply(t *testing.T, f fx, doc string) {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(doc), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(t.Context(), "bootstrap", obj, false)
	require.NoError(t, err)
}

func localSCM(name string) (scm.Provider, error) {
	if name != scmlocal.Name {
		return nil, os.ErrNotExist
	}
	return scmlocal.New(scmlocal.Config{}), nil
}

func codeProject(t *testing.T, f fx, repoURL string) {
	apply(t, f, `{"kind":"Project","metadata":{"name":"code","scope":"unit/dev"},
		"spec":{"repo":{"provider":"local","url":"`+repoURL+`"},"members":["cody"],"defaultBranch":"main"}}`)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","maxTurns":7,"allowedTools":["Read"]}}`)
	apply(t, f, `{"kind":"SandboxTemplate","metadata":{"name":"box","scope":"org"},"spec":{"image":"local","isolation":"process"}}`)
	apply(t, f, `{"kind":"Workflow","metadata":{"name":"build","scope":"project/code"},
		"spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"box","prompt":"go"}}}}`)
}

func TestStartRunFreezesRepoAndProfiles(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, head := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, head, v.Snap.BaseCommit)
	require.Equal(t, engine.RepoSnapshot{Provider: "local", URL: bare, DefaultBranch: "main"}, v.Snap.Repo)
	require.Equal(t, 7, v.Snap.AgentProfiles["coder"].MaxTurns)
	require.Equal(t, "local", v.Snap.SandboxTemplates["box"].Image)
	require.Equal(t, engine.RunBranch(v.State.Run.ID), v.Row.Branch)
	require.Regexp(t, `^bloomery/run-[0-9a-f]{12}$`, v.Row.Branch)

	// Editing the profile afterwards does not reach the running run.
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","maxTurns":99}}`)
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
	require.EqualValues(t, 7, spec["agent"].(map[string]any)["maxTurns"])
	require.Equal(t, audit.UUIDString(tasks[0].ID), spec["taskId"], "the JobSpec carries its task id")
	require.Equal(t, "mock", tasks[0].ReqHarness)
	require.EqualValues(t, 1, tasks[0].ReqIsolation)
	canon, err := jcs.Transform(tasks[0].Jobspec)
	require.NoError(t, err)
	sum := sha256.Sum256(canon)
	require.Equal(t, sum[:], tasks[0].JobspecDigest, "digest = sha256(JCS(JobSpec)), task id included")
}

// TestOptionalSandboxTemplate: a node that names its template as optional
// is admitted without it and runs in the runner's default sandbox, with a
// warning; once the project defines it, new runs freeze it (ADR 0079).
func TestOptionalSandboxTemplate(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	apply(t, f, `{"kind":"Workflow","metadata":{"name":"tooled","scope":"project/code"},
		"spec":{"start":"impl","nodes":{"impl":{"type":"agent","agent":"coder","sandbox":"toolchain","sandboxOptional":true,"prompt":"go"}}}}`)
	sandboxOf := func(v View) map[string]any {
		f.settle(t)
		tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
		require.NoError(t, err)
		require.Len(t, tasks, 1)
		var spec map[string]any
		require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
		return spec["sandbox"].(map[string]any)
	}

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "tooled", nil)
	require.NoError(t, err)
	require.NotContains(t, v.Snap.SandboxTemplates, "toolchain")
	require.Equal(t, []string{`SandboxTemplate "toolchain" is not visible from project code: nodes that name it as optional run in the runner's default sandbox`},
		v.Snap.Warnings)
	require.Equal(t, "", sandboxOf(v)["template"])

	apply(t, f, `{"kind":"SandboxTemplate","metadata":{"name":"toolchain","scope":"project/code"},"spec":{"image":"py-tools","isolation":"process"}}`)
	v, err = f.svc.StartRun(ctx, "cody", "", "code", "tooled", nil)
	require.NoError(t, err)
	require.Empty(t, v.Snap.Warnings)
	sbx := sandboxOf(v)
	require.Equal(t, "toolchain", sbx["template"])
	require.Equal(t, "py-tools", sbx["image"])

	// Without sandboxOptional, admission still requires the template.
	obj, err := api.Parse(map[string]any{"apiVersion": api.APIVersion, "kind": "Workflow",
		"metadata": map[string]any{"name": "strict", "scope": "project/code"},
		"spec": map[string]any{"start": "impl", "nodes": map[string]any{"impl": map[string]any{
			"type": "agent", "agent": "coder", "sandbox": "absent", "prompt": "go"}}}})
	require.NoError(t, err)
	_, err = f.res.Apply(ctx, "bootstrap", obj, false)
	require.ErrorContains(t, err, `SandboxTemplate "absent" is not visible`)
}

func TestStartRunNeedsReadableRepo(t *testing.T) {
	ctx := t.Context()
	noSCM := setup(t)
	bare, _ := bareRepo(t)
	codeProject(t, noSCM, bare)
	_, err := noSCM.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.Equal(t, resource.ReasonReferenceNotFound, code(err))
	require.ErrorContains(t, err, "no SCM provider is configured")

	missing := setup(t, WithSCM(localSCM))
	codeProject(t, missing, filepath.Join(t.TempDir(), "nope.git"))
	_, err = missing.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.Equal(t, resource.ReasonReferenceNotFound, code(err))
	require.ErrorContains(t, err, "cannot read branch main")

	// Approval-only workflows need no repository.
	_, err = noSCM.svc.StartRun(ctx, "olga", "", "other", "w", nil)
	require.NoError(t, err)
}

// pushSkill records a bundle for name whose body is body, as the server
// does on `bloomery skill push`, and returns its digest.
func pushSkill(t *testing.T, f fx, by, name, body string, extra ...skill.File) string {
	t.Helper()
	files := append([]skill.File{{Path: "SKILL.md", Data: []byte("---\nname: " + name + "\ndescription: d\n---\n" + body)}}, extra...)
	b, err := skill.New(files)
	require.NoError(t, err)
	_, err = f.res.RecordSkillBundle(t.Context(), by, b)
	require.NoError(t, err)
	return b.Digest
}

// TestStartRunFreezesSkillDigests (ADR 0025): the nearest visible Skill
// wins, its digest and tier are frozen in the snapshot and the JobSpec, and
// a later bundle does not reach the running run.
func TestStartRunFreezesSkillDigests(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	orgD := pushSkill(t, f, "root", "api-standard", "org\n")
	unitD := pushSkill(t, f, "root", "api-standard", "unit\n", skill.File{Path: "lint.sh", Mode: 0o755, Data: []byte("echo ok\n")})
	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"org"},"spec":{"digest":"`+orgD+`"}}`)
	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"unit/dev"},"spec":{"digest":"`+unitD+`","owners":["olga"]}}`)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","maxTurns":7,"skills":["api-standard"]}}`)

	_, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.Equal(t, resource.ReasonPolicyViolation, code(err))
	require.ErrorContains(t, err, "pending approval")

	_, err = f.res.ApproveSkill(ctx, "root", "unit/dev", "api-standard")
	require.Equal(t, resource.ReasonForbidden, code(err), "root pushed the bundle")
	_, err = f.res.ApproveSkill(ctx, "cody", "unit/dev", "api-standard")
	require.Equal(t, resource.ReasonForbidden, code(err), "not an owner")
	r, err := f.res.ApproveSkill(ctx, "olga", "unit/dev", "api-standard")
	require.NoError(t, err)
	require.Equal(t, resource.SkillApproved, r.State)
	require.Equal(t, 1, r.RiskTier)
	require.Equal(t, "bootstrap", r.Author)

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]api.FrozenSkill{"api-standard": {Digest: unitD, RiskTier: 1}}, v.Snap.Skills, "the unit's skill shadows the org's")

	newD := pushSkill(t, f, "root", "api-standard", "v2\n")
	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"unit/dev"},"spec":{"digest":"`+newD+`","owners":["olga"]}}`)
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
	require.Equal(t, []any{map[string]any{"name": "api-standard", "digest": unitD}}, spec["agent"].(map[string]any)["skills"])

	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.ErrorContains(t, err, "pending approval", "a new bundle needs a new approval")

	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","skills":["missing"]}}`)
	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.Equal(t, resource.ReasonReferenceNotFound, code(err))
	require.ErrorContains(t, err, `Skill "missing" is not visible`)
}

// TestSkillSharingAndLifecycle (ADR 0025): sharedWith reaches another
// unit's projects; tier 0 at project scope needs no approval; deprecation
// warns and sunset refuses.
func TestSkillSharingAndLifecycle(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	apply(t, f, `{"kind":"Unit","metadata":{"name":"ops","scope":"org"},"spec":{}}`)
	sharedD := pushSkill(t, f, "root", "runbook", "ops\n")
	apply(t, f, `{"kind":"Skill","metadata":{"name":"runbook","scope":"unit/ops"},
		"spec":{"digest":"`+sharedD+`","sharedWith":["unit/dev"],"deprecated":"use runbook-v2"}}`)
	_, err := f.res.ApproveSkill(ctx, "olga", "unit/ops", "runbook")
	require.Equal(t, resource.ReasonForbidden, code(err), "no owners: approvers need apply rights at the scope")
	_, err = f.res.ApproveSkill(ctx, "bootstrap", "unit/ops", "runbook")
	require.Equal(t, resource.ReasonForbidden, code(err), "bootstrap wrote the Skill")
	_, err = f.res.ApproveSkill(ctx, "root", "unit/ops", "runbook")
	require.Equal(t, resource.ReasonForbidden, code(err), "root pushed the bundle")
	localD := pushSkill(t, f, "cody", "notes", "project\n")
	apply(t, f, `{"kind":"Skill","metadata":{"name":"notes","scope":"project/code"},"spec":{"digest":"`+localD+`"}}`)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","skills":["runbook","notes"]}}`)

	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.ErrorContains(t, err, `skill "runbook" (unit/ops) is pending approval`)
	apply(t, f, `{"kind":"Organization","metadata":{"name":"acme"},"spec":{"admins":["root","ada"]}}`)
	canApprove := func(actor string) bool {
		rs, err := f.res.SkillReviews(ctx, actor, "unit/ops")
		require.NoError(t, err)
		require.Len(t, rs, 1)
		require.Equal(t, "root", rs[0].PushedBy)
		return rs[0].CanApprove
	}
	require.True(t, canApprove("ada"), "an org admin who did not write it")
	require.False(t, canApprove("root"), "root pushed the bundle")
	require.False(t, canApprove("olga"), "no apply rights")
	_, err = f.res.ApproveSkill(ctx, "ada", "unit/ops", "runbook")
	require.NoError(t, err)

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, sharedD, v.Snap.Skills["runbook"].Digest)
	require.Equal(t, localD, v.Snap.Skills["notes"].Digest, "tier 0 at project scope is auto-approved")
	require.Equal(t, []string{`skill "runbook" is deprecated: use runbook-v2`}, v.Snap.Warnings)

	reviews, err := f.res.SkillReviews(ctx, "admin", "")
	require.NoError(t, err)
	states := map[string]string{}
	for _, r := range reviews {
		states[r.Scope+"/"+r.Name] = r.State
	}
	require.Equal(t, map[string]string{"unit/ops/runbook": resource.SkillApproved, "project/code/notes": resource.SkillAutoApproved}, states)

	apply(t, f, `{"kind":"Skill","metadata":{"name":"runbook","scope":"unit/ops"},
		"spec":{"digest":"`+sharedD+`","sharedWith":["unit/dev"],"sunset":"2000-01-01"}}`)
	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.ErrorContains(t, err, "reached its sunset on 2000-01-01")
}

// TestStartRunFreezesMcpServers (ADR 0025): McpServer admission checks the
// transport and pins; a run freezes what the runner needs to reach each
// server and the JobSpec carries it.
func TestStartRunFreezesMcpServers(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	pin := strings.Repeat("a", 64)
	for doc, want := range map[string]string{
		`{"kind":"McpServer","metadata":{"name":"bad","scope":"org"},"spec":{"transport":"http","url":"file:///x"}}`:                               "needs an http(s) URL",
		`{"kind":"McpServer","metadata":{"name":"bad","scope":"org"},"spec":{"transport":"stdio","url":"https://x"}}`:                              "a stdio MCP server has no URL",
		`{"kind":"McpServer","metadata":{"name":"bad","scope":"org"},"spec":{"transport":"stdio","command":["x"],"toolPins":{"a":"` + pin + `"}}}`: "fronts http and image servers",
		`{"kind":"McpServer","metadata":{"name":"bad","scope":"org"},"spec":{"transport":"http","url":"https://x","toolPins":{"a":"nope"}}}`:       "64 lowercase hex digits",
	} {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		_, err = f.res.Apply(ctx, "bootstrap", obj, false)
		require.ErrorContains(t, err, want)
	}
	apply(t, f, `{"kind":"McpServer","metadata":{"name":"jira","scope":"org"},
		"spec":{"transport":"http","url":"https://jira.example/mcp","toolPins":{"search":"`+pin+`"}}}`)
	apply(t, f, `{"kind":"McpServer","metadata":{"name":"fs","scope":"unit/dev"},"spec":{"transport":"stdio","command":["mcp-fs","."]}}`)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","mcpServers":["jira","fs"]}}`)

	_, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.ErrorContains(t, err, "pending approval of spec")
	require.ErrorContains(t, err, "bloomery mcp approve jira --scope org")
	digests := map[string]string{}
	for _, s := range [][2]string{{"org", "jira"}, {"unit/dev", "fs"}} {
		r, err := f.res.ApproveMcpServer(ctx, "root", s[0], s[1])
		require.NoError(t, err)
		digests[s[1]] = r.Digest
	}
	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, "https://jira.example/mcp", v.Snap.McpServers["jira"].URL)
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
	// Each server carries the digest its approval was given to (ADR 0049).
	require.Equal(t, []any{
		map[string]any{"name": "jira", "transport": "http", "url": "https://jira.example/mcp", "toolPins": map[string]any{"search": pin},
			"digest": digests["jira"]},
		map[string]any{"name": "fs", "transport": "stdio", "command": []any{"mcp-fs", "."}, "digest": digests["fs"]},
	}, spec["agent"].(map[string]any)["mcpServers"])
	require.NotEmpty(t, digests["jira"])

	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},"spec":{"harness":"mock","mcpServers":["ghost"]}}`)
	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.ErrorContains(t, err, `McpServer "ghost" is not visible`)
}

// TestRequiredSkillsCannotBeShadowed (ADR 0025): a Skill below a layer that
// requires its name is rejected, and so is a policy that would require a
// name already defined below it.
func TestRequiredSkillsCannotBeShadowed(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	parse := func(doc string) api.Object {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(doc), &m))
		m["apiVersion"] = api.APIVersion
		obj, err := api.Parse(m)
		require.NoError(t, err)
		return obj
	}
	try := func(doc string) error {
		_, err := f.res.Apply(ctx, "bootstrap", parse(doc), false)
		return err
	}
	d := pushSkill(t, f, "root", "secure", "be careful\n")
	lint := pushSkill(t, f, "root", "lint", "lint\n")
	apply(t, f, `{"kind":"Skill","metadata":{"name":"lint","scope":"project/code"},"spec":{"digest":"`+lint+`"}}`)

	err := try(`{"kind":"Policy","metadata":{"name":"base","scope":"org"},"spec":{"mandatory":{"skills":{"required":["secure","lint"]}}}}`)
	require.Equal(t, resource.ReasonConflict, code(err))
	require.ErrorContains(t, err, `skill "lint" is defined at project/code`)

	apply(t, f, `{"kind":"Policy","metadata":{"name":"base","scope":"org"},"spec":{"mandatory":{"skills":{"required":["secure"]}}}}`)
	apply(t, f, `{"kind":"Skill","metadata":{"name":"secure","scope":"org"},"spec":{"digest":"`+d+`"}}`)
	for _, scope := range []string{"unit/dev", "project/code"} {
		err := try(`{"kind":"Skill","metadata":{"name":"secure","scope":"` + scope + `"},"spec":{"digest":"` + d + `"}}`)
		require.Equal(t, resource.ReasonConflict, code(err), scope)
		require.ErrorContains(t, err, "required by org (skills.required)", scope)
	}
	apply(t, f, `{"kind":"Skill","metadata":{"name":"secure","scope":"org"},"spec":{"digest":"`+d+`","version":"2"}}`)
}

// TestSkillGroupOwners (ADR 0025): unit:<path> names that unit's admins and
// project:<name> that project's owners; other forms are rejected.
func TestSkillGroupOwners(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	ctx := t.Context()
	apply(t, f, `{"kind":"Unit","metadata":{"name":"dev","scope":"org"},"spec":{"admins":["uma"]}}`)
	d := pushSkill(t, f, "root", "guide", "g\n")
	obj := func(owners string) api.Object {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(`{"kind":"Skill","metadata":{"name":"guide","scope":"org"},"spec":{"digest":"`+d+`","owners":`+owners+`}}`), &m))
		m["apiVersion"] = api.APIVersion
		o, err := api.Parse(m)
		require.NoError(t, err)
		return o
	}
	_, err := f.res.Apply(ctx, "bootstrap", obj(`["team:x"]`), false)
	require.Equal(t, resource.ReasonInvalid, code(err))
	require.ErrorContains(t, err, "unit:<path>")

	_, err = f.res.Apply(ctx, "bootstrap", obj(`["unit:dev","project:p"]`), false)
	require.NoError(t, err)
	_, err = f.res.ApproveSkill(ctx, "mia", "org", "guide")
	require.Equal(t, resource.ReasonForbidden, code(err), "a project member is not an owner")
	reviews, err := f.res.SkillReviews(ctx, "owner", "org")
	require.NoError(t, err)
	require.True(t, reviews[0].CanApprove, "project p's owner")
	_, err = f.res.ApproveSkill(ctx, "uma", "org", "guide")
	require.NoError(t, err, "unit dev's admin")
}

// TestMcpServerReview (ADR 0027): the spec digest is approved by an owner
// who did not write it; owners and description are outside the digest, a
// new URL needs a new review, and going back to an approved spec does not.
func TestMcpServerReview(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	ctx := t.Context()
	srv := func(url, desc string) string {
		return `{"kind":"McpServer","metadata":{"name":"jira","scope":"org"},"spec":{"transport":"http","url":"` + url +
			`","description":"` + desc + `","owners":["ada","unit:dev"]}}`
	}
	err := tryApply(t, f, `{"kind":"McpServer","metadata":{"name":"x","scope":"org"},"spec":{"transport":"http","url":"https://x","owners":["team:a"]}}`)
	require.Equal(t, resource.ReasonInvalid, code(err))

	apply(t, f, srv("https://jira.example/mcp", "v1"))
	list, err := f.res.McpServerReviews(ctx, "ada", "org")
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, resource.SkillPending, list[0].State)
	require.True(t, list[0].CanApprove)
	first := list[0].Digest

	_, err = f.res.ApproveMcpServer(ctx, "bootstrap", "org", "jira")
	require.Equal(t, resource.ReasonForbidden, code(err), "the author")
	_, err = f.res.ApproveMcpServer(ctx, "root", "org", "jira")
	require.Equal(t, resource.ReasonForbidden, code(err), "not an owner")
	r, err := f.res.ApproveMcpServer(ctx, "ada", "org", "jira")
	require.NoError(t, err)
	require.Equal(t, resource.SkillApproved, r.State)
	require.Equal(t, "ada", r.ApprovedBy)

	apply(t, f, srv("https://jira.example/mcp", "v1, reworded"))
	list, err = f.res.McpServerReviews(ctx, "ada", "org")
	require.NoError(t, err)
	require.Equal(t, resource.SkillApproved, list[0].State, "description is not reviewed")

	apply(t, f, srv("https://evil.example/mcp", "v1"))
	list, err = f.res.McpServerReviews(ctx, "ada", "org")
	require.NoError(t, err)
	require.Equal(t, resource.SkillPending, list[0].State)
	require.NotEqual(t, first, list[0].Digest)

	apply(t, f, srv("https://jira.example/mcp", "v1"))
	list, err = f.res.McpServerReviews(ctx, "ada", "org")
	require.NoError(t, err)
	require.Equal(t, resource.SkillApproved, list[0].State, "an approved spec stays approved")

	_, err = f.res.ApproveMcpServer(ctx, "ada", "org", "jira")
	require.NoError(t, err, "approving again is a no-op")
}

func tryApply(t *testing.T, f fx, doc string) error {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(doc), &m))
	m["apiVersion"] = api.APIVersion
	obj, err := api.Parse(m)
	require.NoError(t, err)
	_, err = f.res.Apply(t.Context(), "bootstrap", obj, false)
	return err
}
