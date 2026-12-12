package runner

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

// hostMounts stands in for a container sandbox in these tests: the
// process sandbox cannot keep a mount read-only, so this provider drops
// the flag (recording it) and points the mounted paths named in commands
// and environment at their host directories.
type hostMounts struct {
	inner  sandbox.Provider
	mounts *[][]sandbox.Mount
}

func (p hostMounts) Info() sandbox.ProviderInfo { return p.inner.Info() }

func (p hostMounts) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	*p.mounts = append(*p.mounts, slices.Clone(spec.Mounts))
	paths := map[string]string{}
	var kept []sandbox.Mount
	for _, m := range spec.Mounts {
		if m.ReadOnly {
			paths[m.Target] = m.Source
			continue
		}
		kept = append(kept, m)
	}
	spec.Mounts = kept
	sb, err := p.inner.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return hostPaths{Sandbox: sb, paths: paths}, nil
}

type hostPaths struct {
	sandbox.Sandbox
	paths map[string]string
}

func (s hostPaths) Exec(ctx context.Context, req sandbox.ExecRequest) (sandbox.ExecResult, error) {
	fix := func(v string) string {
		for target, src := range s.paths {
			v = strings.ReplaceAll(v, target, src)
		}
		return v
	}
	env := maps.Clone(req.Env)
	for k, v := range env {
		env[k] = fix(v)
	}
	req.Env = env
	return s.Sandbox.Exec(ctx, req)
}

// holdoutClient serves holdout bundles and records uploads.
type holdoutClient struct {
	*uploads
	bundles rulesClient
}

func (c holdoutClient) FetchCheckRules(ctx context.Context, req *connect.Request[bloomeryv1.FetchCheckRulesRequest]) (*connect.Response[bloomeryv1.FetchCheckRulesResponse], error) {
	return c.bundles.FetchCheckRules(ctx, req)
}

func holdoutBundle(t *testing.T, script string) bundle.Bundle {
	t.Helper()
	b, err := bundle.New([]bundle.File{{Path: "run.sh", Mode: 0o755, Data: []byte(script)}})
	require.NoError(t, err)
	return b
}

// holdoutExec is an agent task whose commit adds feature.txt, with one
// pack's holdout checks.
func holdoutExec(t *testing.T, script string, verify verifySpec) (*execution, *workspace, string, *[][]sandbox.Mount, *fakeLogs) {
	t.Helper()
	ctx := t.Context()
	repo, base := bare(t)
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "task"), repo, "", base, "", "bloomery/run-1")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, "feature.txt"), []byte("answer=42\n"), 0o600))
	sha, _, err := ws.commit(ctx, commitInfo{TaskID: "t1", RunID: "run-1", NodeKey: "impl"})
	require.NoError(t, err)

	b := holdoutBundle(t, script)
	verify.Holdouts = []holdoutRef{{Pack: "qa", Digest: b.Digest, Run: "sh $" + EnvHoldout + "/run.sh"}}
	spec := jobSpec{Kind: kindAgent, TaskID: "t1", Verify: &verify}
	var mounts [][]sandbox.Mount
	r := &Runner{sandbox: hostMounts{inner: sandboxprocess.New(sandboxprocess.Config{}), mounts: &mounts},
		client: holdoutClient{uploads: &uploads{got: map[string][]byte{}}, bundles: rulesClient{bundles: map[string][]byte{b.Digest: b.Tar}}}}
	fl := &fakeLogs{}
	lctx, cancel := context.WithCancel(ctx)
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(lctx, fl, "t", "l", slog.New(slog.DiscardHandler), nil)}
	t.Cleanup(func() { cancel(); x.logs.wait() })
	return x, ws, sha, &mounts, fl
}

const secretHint = "HOLDOUT-ASSERTION-expected-42"

// ADR 0058: the holdout runs on the commit's files in a fresh sandbox;
// only whether it passed leaves the runner.
func TestHoldoutRunsOnTheCommit(t *testing.T) {
	pass := "echo " + secretHint + "; grep -q answer=42 feature.txt\n"
	x, ws, sha, mounts, fl := holdoutExec(t, pass, verifySpec{})
	require.True(t, x.freshVerifyNeeded(), "holdouts alone call for the fresh sandbox")
	require.NoError(t, x.freshVerify(t.Context(), ws, sha))
	require.Len(t, x.holdouts, 1)
	require.True(t, x.holdouts[0].Passed)
	require.Equal(t, "qa", x.holdouts[0].Pack)
	require.Nil(t, x.report, "no project checks ran")
	require.Contains(t, (*mounts)[0], sandbox.Mount{Source: x.holdoutDir, Target: api.HoldoutMount, ReadOnly: true})
	x.logs.flush(t.Context(), true)
	require.Contains(t, fl.text("system"), "holdout checks of pack qa: passed")
	require.NotContains(t, fl.text("stdout")+fl.text("stderr")+fl.text("system"), secretHint, "the holdout's output is withheld")
}

func TestHoldoutFailureFailsTheTask(t *testing.T) {
	failing := "echo " + secretHint + " >&2; grep -q answer=43 feature.txt\n"
	x, ws, sha, _, fl := holdoutExec(t, failing, verifySpec{})
	err := x.freshVerify(t.Context(), ws, sha)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "holdout_failed", te.code)
	require.Contains(t, te.msg, "pack qa")
	require.NotContains(t, te.msg, secretHint)
	require.False(t, x.holdouts[0].Passed)
	x.logs.flush(t.Context(), true)
	require.NotContains(t, fl.text("stdout")+fl.text("stderr")+fl.text("system"), secretHint)
}

// With fresh checks on, the project's checks run first; a failure there
// stops before the holdout.
func TestHoldoutAfterFreshChecks(t *testing.T) {
	v := verifySpec{Enabled: true, FreshSandbox: true, Commands: map[string]string{"test": "test -f feature.txt"}}
	x, ws, sha, _, _ := holdoutExec(t, "true\n", v)
	x.report = &verifyReport{Result: statusPassed}
	require.NoError(t, x.freshVerify(t.Context(), ws, sha))
	require.True(t, x.report.FreshSandbox)
	require.Len(t, x.holdouts, 1)

	v.Commands["test"] = "false"
	x, ws, sha, _, _ = holdoutExec(t, "true\n", v)
	x.report = &verifyReport{Result: statusPassed}
	var te *taskError
	require.ErrorAs(t, x.freshVerify(t.Context(), ws, sha), &te)
	require.Equal(t, "verify_failed", te.code)
	require.Empty(t, x.holdouts, "the holdout does not run after a failed check")
}

// The holdout bundles exist only once the agent's sandbox is gone, and no
// sandbox an agent works in mounts them.
func TestHoldoutNeverMountedForTheAgent(t *testing.T) {
	x, _, _, _, _ := holdoutExec(t, "true\n", verifySpec{})
	var got sandbox.Spec
	x.r.sandbox = recordingProvider{spec: &got}
	_, _ = x.sandbox(t.Context(), t.TempDir(), true)
	require.Empty(t, got.Mounts[1:], "not prepared yet")
	require.NoError(t, x.prepareHoldouts(t.Context(), filepath.Join(t.TempDir(), holdoutDir)))
	_, _ = x.sandbox(t.Context(), t.TempDir(), true)
	require.Len(t, got.Mounts, 1, "an agent's sandbox never mounts holdouts")
	_, _ = x.sandbox(t.Context(), t.TempDir(), false)
	require.Contains(t, got.Mounts, sandbox.Mount{Source: x.holdoutDir, Target: api.HoldoutMount, ReadOnly: true})
}

func TestFreshVerifyNeeded(t *testing.T) {
	h := []holdoutRef{{Pack: "qa"}}
	passed, failed := &verifyReport{Result: statusPassed}, &verifyReport{Result: statusFailed}
	for name, c := range map[string]struct {
		kind   string
		verify *verifySpec
		report *verifyReport
		want   bool
	}{
		"fresh checks":                 {kindAgent, &verifySpec{Enabled: true, FreshSandbox: true}, passed, true},
		"fresh checks, verify off":     {kindAgent, &verifySpec{FreshSandbox: true}, nil, false},
		"holdouts without checks":      {kindAgent, &verifySpec{Holdouts: h}, nil, true},
		"holdouts after passed checks": {kindAgent, &verifySpec{Enabled: true, Holdouts: h}, passed, true},
		"holdouts after failed checks": {kindAgent, &verifySpec{Enabled: true, Holdouts: h}, failed, false},
		"nothing":                      {kindAgent, &verifySpec{Enabled: true}, passed, false},
		"script task":                  {kindScript, &verifySpec{Holdouts: h}, nil, false},
	} {
		x := &execution{spec: jobSpec{Kind: c.kind, Verify: c.verify}, report: c.report}
		require.Equal(t, c.want, x.freshVerifyNeeded(), name)
	}
}

func TestHoldoutFetchFailures(t *testing.T) {
	b := holdoutBundle(t, "true\n")
	other := holdoutBundle(t, "false\n")
	for name, ref := range map[string]holdoutRef{
		"wrong bytes for the digest": {Pack: "qa", Digest: other.Digest},
		"server refuses":             {Pack: "qa", Digest: "sha256:cd"},
		"pack name leaves the dir":   {Pack: "../qa", Digest: b.Digest},
	} {
		t.Run(name, func(t *testing.T) {
			x, _, _ := newExec(t, jobSpec{TaskID: "t1", Verify: &verifySpec{Holdouts: []holdoutRef{ref}}})
			x.r.client = rulesClient{bundles: map[string][]byte{b.Digest: b.Tar, other.Digest: b.Tar}}
			var te *taskError
			require.ErrorAs(t, x.prepareHoldouts(t.Context(), t.TempDir()), &te)
			require.Equal(t, "holdout_failed", te.code)
			require.Empty(t, x.holdoutDir)
		})
	}
}
