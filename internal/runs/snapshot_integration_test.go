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

// TestStartRunFreezesSkillDigests (ADR 0025): the nearest visible Skill
// wins, its digest is frozen in the snapshot and the JobSpec, and pushing a
// new bundle later does not reach the running run.
func TestStartRunFreezesSkillDigests(t *testing.T) {
	f := setup(t, WithSCM(localSCM))
	bare, _ := bareRepo(t)
	codeProject(t, f, bare)
	ctx := t.Context()
	d := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"org"},"spec":{"digest":"`+d("a")+`"}}`)
	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"unit/dev"},"spec":{"digest":"`+d("b")+`"}}`)
	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","maxTurns":7,"skills":["api-standard"]}}`)

	v, err := f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"api-standard": d("b")}, v.Snap.Skills, "the unit's skill shadows the org's")

	apply(t, f, `{"kind":"Skill","metadata":{"name":"api-standard","scope":"unit/dev"},"spec":{"digest":"`+d("c")+`"}}`)
	f.settle(t)
	tasks, err := f.st.Queries().ListTasks(ctx, v.Row.ID)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(tasks[0].Jobspec, &spec))
	require.Equal(t, []any{map[string]any{"name": "api-standard", "digest": d("b")}}, spec["agent"].(map[string]any)["skills"])

	apply(t, f, `{"kind":"AgentProfile","metadata":{"name":"coder","scope":"unit/dev"},
		"spec":{"harness":"mock","skills":["missing"]}}`)
	_, err = f.svc.StartRun(ctx, "cody", "", "code", "build", nil)
	require.Equal(t, resource.ReasonReferenceNotFound, code(err))
	require.ErrorContains(t, err, `Skill "missing" is not visible`)
}
