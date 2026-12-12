package runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	harnessmock "github.com/duongbinh2k1/bloomery/plugins/harness-mock"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

// uploads records artifacts the runner sends; other calls are not expected.
type uploads struct {
	bloomeryv1connect.RunnerServiceClient
	got map[string][]byte
}

func (u *uploads) UploadArtifact(_ context.Context, req *connect.Request[bloomeryv1.UploadArtifactRequest]) (*connect.Response[bloomeryv1.UploadArtifactResponse], error) {
	u.got[req.Msg.GetPath()] = req.Msg.GetContent()
	return connect.NewResponse(&bloomeryv1.UploadArtifactResponse{}), nil
}

// storyBranches pushes two branches off base, each adding one file: they
// merge cleanly, and a check can tell whether both are present.
func storyBranches(t *testing.T, repo string) {
	t.Helper()
	w := filepath.Join(t.TempDir(), "w")
	gitT(t, filepath.Dir(w), "clone", repo, w)
	for _, story := range []string{"a", "b"} {
		gitT(t, w, "checkout", "-q", "-B", "story-"+story, "origin/main")
		require.NoError(t, os.WriteFile(filepath.Join(w, story+".txt"), []byte(story), 0o600))
		gitT(t, w, "add", ".")
		gitT(t, w, "commit", "-q", "-m", "story "+story)
		gitT(t, w, "push", "-q", "origin", "HEAD:refs/heads/story-"+story)
	}
}

// integrateExec prepares an integrate task over the two story branches,
// checking the merged commit with test.
func integrateExec(t *testing.T, test string) (*execution, *workspace, *uploads, string) {
	t.Helper()
	ctx := t.Context()
	repo, base := bare(t)
	storyBranches(t, repo)
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	mirror, err := g.mirror(ctx, t.TempDir(), repo)
	require.NoError(t, err)
	const runBranch = "bloomery/run-1"
	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "task"), repo, mirror, base, runBranch, runBranch)
	require.NoError(t, err)

	spec := jobSpec{Kind: kindIntegrate, TaskID: "t-int", RunID: "run-1", NodeKey: "fan",
		Integrate: &integrateSpec{Strategy: "sequential", OnConflict: "fail", Branches: []string{"story-a", "story-b"}},
		Verify:    &verifySpec{Enabled: true, Checks: []string{"lint"}, Commands: map[string]string{"test": test, "lint": "true"}},
		Sandbox:   &sandboxSection{Setup: []string{"touch .setup-ran"}}}
	spec.Repo.PushRef = runBranch
	up := &uploads{got: map[string][]byte{}}
	r := &Runner{sandbox: sandboxprocess.New(sandboxprocess.Config{}), client: up}
	fl := &fakeLogs{}
	lctx, cancel := context.WithCancel(ctx)
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(lctx, fl, "t", "l", slog.New(slog.DiscardHandler), nil)}
	t.Cleanup(func() { cancel(); x.logs.wait() })
	return x, ws, up, repo
}

func uploadedReport(t *testing.T, up *uploads) verifyReport {
	t.Helper()
	var rep verifyReport
	require.NoError(t, json.Unmarshal(up.got[VerifyReportPath], &rep))
	return rep
}

// ADR 0045: the merged commit is checked before it is pushed.
func TestIntegrateVerifiesMergedCommit(t *testing.T) {
	x, ws, up, repo := integrateExec(t, "test -f a.txt && test -f b.txt && test -f .setup-ran")
	out, err := x.integrate(t.Context(), ws)
	require.NoError(t, err)
	require.Equal(t, out.commit, gitT(t, repo, "rev-parse", "bloomery/run-1"), "the checked commit is the one pushed")
	require.Equal(t, &evidence.Changes{Files: []string{"a.txt", "b.txt"}, FileCount: 2, Added: 2}, out.changes,
		"the merged stories, against the run branch before integration")
	require.Len(t, out.artifacts, 1)
	require.Equal(t, VerifyReportArtifact, out.artifacts[0].GetName())
	rep := uploadedReport(t, up)
	require.Equal(t, statusPassed, rep.Result)
	names := map[string]string{}
	for _, c := range rep.Checks {
		names[c.Name] = c.Status
	}
	require.Equal(t, map[string]string{"build": statusSkipped, "test": statusPassed, "contract": statusSkipped, "lint": statusPassed}, names)
}

// Stories that pass alone and break together: nothing is pushed.
func TestIntegrateVerifyFailureLeavesBranchAlone(t *testing.T) {
	x, ws, up, repo := integrateExec(t, "! { test -f a.txt && test -f b.txt; }")
	out, err := x.integrate(t.Context(), ws)
	var te *taskError
	require.True(t, errors.As(err, &te))
	require.Equal(t, CodeIntegrateVerify, te.code)
	require.Contains(t, te.msg, "test")
	require.Empty(t, gitT(t, repo, "branch", "--list", "bloomery/run-1"), "the run branch was not pushed")
	require.Len(t, out.artifacts, 1, "the failed report is still attested")
	require.Equal(t, statusFailed, uploadedReport(t, up).Result)
	require.Equal(t, statusFailed, x.report.Result)
}

// Without verify the integrate task needs no sandbox and uploads nothing.
func TestIntegrateWithoutVerify(t *testing.T) {
	x, ws, up, repo := integrateExec(t, "false")
	x.spec.Verify, x.r.sandbox = nil, nil
	out, err := x.integrate(t.Context(), ws)
	require.NoError(t, err)
	require.Equal(t, out.commit, gitT(t, repo, "rev-parse", "bloomery/run-1"))
	require.Empty(t, out.artifacts)
	require.Empty(t, up.got)
}

// conflictExec prepares an integrate task under agentFix over two stories
// that both write shared.txt, so the second merge conflicts; the mock
// agent does step on node "fan".
func conflictExec(t *testing.T, step harnessmock.Step) (*execution, *workspace, string) {
	t.Helper()
	ctx := t.Context()
	repo, base := bare(t)
	w := filepath.Join(t.TempDir(), "w")
	gitT(t, filepath.Dir(w), "clone", repo, w)
	for _, story := range []string{"a", "b"} {
		gitT(t, w, "checkout", "-q", "-B", "story-"+story, "origin/main")
		require.NoError(t, os.WriteFile(filepath.Join(w, "shared.txt"), []byte("from "+story+"\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(w, story+".txt"), []byte(story), 0o600))
		gitT(t, w, "add", ".")
		gitT(t, w, "commit", "-q", "-m", "story "+story)
		gitT(t, w, "push", "-q", "origin", "HEAD:refs/heads/story-"+story)
	}
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	mirror, err := g.mirror(ctx, t.TempDir(), repo)
	require.NoError(t, err)
	const runBranch = "bloomery/run-1"
	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "task"), repo, mirror, base, runBranch, runBranch)
	require.NoError(t, err)

	spec := jobSpec{Kind: kindIntegrate, TaskID: "t-int", RunID: "run-1", NodeKey: "fan",
		Integrate: &integrateSpec{Strategy: "sequential", OnConflict: onConflictAgentFix, Branches: []string{"story-a", "story-b"}},
		Agent:     &agentSection{Harness: "mock", Prompt: "resolve"},
		Verify:    &verifySpec{ProtectedPaths: []string{"ci/**"}},
		Sandbox:   &sandboxSection{}}
	spec.Repo.PushRef = runBranch
	mock := harnessmock.New(harnessmock.Config{Script: &harnessmock.Script{Nodes: map[string]harnessmock.Step{"fan": step}}})
	r := &Runner{sandbox: sandboxprocess.New(sandboxprocess.Config{}), client: &uploads{got: map[string][]byte{}},
		harnesses: map[string]harness.Harness{"mock": mock}, scanner: sharedScanner(t)}
	fl := &fakeLogs{}
	lctx, cancel := context.WithCancel(ctx)
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(lctx, fl, "t", "l", slog.New(slog.DiscardHandler), nil)}
	t.Cleanup(func() { cancel(); x.logs.wait() })
	return x, ws, repo
}

// ADR 0047: the agent resolves the conflict, the merge is committed with
// both parents and the task's trailers, and the resolution is recorded.
func TestIntegrateAgentFixResolvesConflict(t *testing.T) {
	x, ws, repo := conflictExec(t, harnessmock.Step{Files: []harnessmock.FileChange{{Path: "shared.txt", Content: "from a and b\n"},
		{Path: harness.StateDir + "/session.json", Content: "{}"}, {Path: outputsPath, Content: "{}"}}, CostUSD: 0.5})
	x.spec.Verify.Enabled, x.spec.Verify.Commands = true, map[string]string{"test": "grep -q 'a and b' shared.txt"}
	out, err := x.integrate(t.Context(), ws)
	require.NoError(t, err)

	require.Equal(t, out.commit, gitT(t, repo, "rev-parse", "bloomery/run-1"))
	require.Equal(t, "from a and b", gitT(t, repo, "show", out.commit+":shared.txt"))
	require.Len(t, strings.Fields(gitT(t, repo, "log", "-1", "--format=%P", out.commit)), 2, "a merge commit")
	require.Contains(t, gitT(t, repo, "log", "-1", "--format=%B", out.commit), "Bloomery-Task: t-int")
	require.Empty(t, gitT(t, repo, "ls-tree", "-r", "--name-only", out.commit, ".bloomery"), "the harness's own files are not committed")
	want := []evidence.ResolvedConflict{{Branch: "story-b", Files: []string{"shared.txt"}}}
	require.Equal(t, want, x.resolved)
	require.Equal(t, []any{map[string]any{"branch": "story-b", "files": []any{"shared.txt"}}}, out.outputs["resolved"])
	require.InDelta(t, 0.5, out.usage.CostUSD, 1e-9, "the agent's spend is the task's")
	require.Equal(t, []string{"a.txt", "b.txt", "shared.txt"}, out.changes.Files)
	require.True(t, x.agentRan)
	require.Equal(t, statusPassed, x.report.Result, "verify ran on the resolved merge")
}

// A conflict the agent does not resolve cleanly pushes nothing.
func TestIntegrateAgentFixFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		step  harnessmock.Step
		edit  func(*execution)
		code  string
		msg   string
		agent bool
	}{
		"markers left": {step: harnessmock.Step{}, code: CodeMergeConflict, msg: "left conflict markers in shared.txt", agent: true},
		"protected path": {step: harnessmock.Step{Files: []harnessmock.FileChange{{Path: "shared.txt", Content: "ok\n"}, {Path: "ci/check.sh", Content: "true"}}},
			code: codeProtectedPath, msg: "ci/check.sh", agent: true},
		"secret": {step: harnessmock.Step{Files: []harnessmock.FileChange{{Path: "shared.txt", Content: "token = \"" + fakeGitHubToken() + "\"\n"}}},
			code: "secret_detected", msg: "shared.txt:1", agent: true},
		"harness fails": {step: harnessmock.Step{ExitCode: 3}, code: "harness_failed", agent: true},
		"budget spent": {edit: func(x *execution) {
			x.spec.Budget = &struct {
				MaxUSD float64 `json:"maxUsd"`
			}{MaxUSD: 0}
		}, code: CodeMergeConflict, msg: "budget is spent"},
		"onConflict fail": {edit: func(x *execution) { x.spec.Integrate.OnConflict = onConflictFail }, code: CodeMergeConflict, msg: "conflicts in: shared.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			x, ws, repo := conflictExec(t, tc.step)
			if tc.edit != nil {
				tc.edit(x)
			}
			_, err := x.integrate(t.Context(), ws)
			var te *taskError
			require.ErrorAs(t, err, &te)
			require.Equal(t, tc.code, te.code, te.msg)
			require.Contains(t, te.msg, tc.msg)
			require.Empty(t, gitT(t, repo, "branch", "--list", "bloomery/run-1"), "nothing was pushed")
			require.Empty(t, x.resolved)
			require.Equal(t, tc.agent, x.agentRan)
		})
	}
}

func TestIntegrateAgentFixNeedsAgent(t *testing.T) {
	x, ws, _ := conflictExec(t, harnessmock.Step{})
	x.spec.Agent = nil
	_, err := x.integrate(t.Context(), ws)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "invalid_jobspec", te.code)
}
