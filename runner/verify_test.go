package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func TestMarkdownHeadings(t *testing.T) {
	h := markdownHeadings([]byte("# Title\n## Context ##\n```\n# not a heading\n```\n#nospace\n####### seven\n### Decision\n"))
	require.Equal(t, map[string]bool{"title": true, "context": true, "decision": true}, h)
}

func spec(t *testing.T, raw string) jobSpec {
	t.Helper()
	var s jobSpec
	require.NoError(t, json.Unmarshal([]byte(raw), &s))
	return s
}

func put(t *testing.T, sb sandbox.Sandbox, files map[string]string) {
	t.Helper()
	var fs []sandbox.File
	for p, c := range files {
		fs = append(fs, sandbox.File{Path: p, Data: []byte(c), Mode: 0o644})
	}
	require.NoError(t, sb.PutFiles(t.Context(), fs))
}

func TestContractCheck(t *testing.T) {
	s := spec(t, `{"taskId":"t","produces":[
		{"type":"design","path":"docs/design.md","schema":{"requiredHeadings":["Context","Decision"]}},
		{"type":"api","path":"api.yaml","schema":{"jsonSchema":{"type":"object","required":["name"]}}},
		{"type":"cfg","path":"cfg.json","schema":{"jsonSchema":{"type":"object","properties":{"n":{"type":"integer"}}}}},
		{"type":"notes.md","path":"notes.md"}]}`)
	x, sb, _ := newExec(t, s)

	c := x.contract(t.Context(), sb)
	require.Equal(t, statusFailed, c.Status)
	for _, p := range []string{"docs/design.md", "api.yaml", "cfg.json", "notes.md"} {
		require.Contains(t, c.Output, p+": declared artifact was not produced")
	}

	put(t, sb, map[string]string{"docs/design.md": "# Design\n## Context\n", "api.yaml": "title: x\n", "cfg.json": `{"n":"two"}`, "notes.md": "x"})
	c = x.contract(t.Context(), sb)
	require.Equal(t, statusFailed, c.Status)
	require.Contains(t, c.Output, `docs/design.md: missing required heading "Decision"`)
	require.Contains(t, c.Output, "api.yaml: does not match its JSON Schema")
	require.Contains(t, c.Output, "cfg.json: does not match its JSON Schema")
	require.NotContains(t, c.Output, "Context")

	put(t, sb, map[string]string{"docs/design.md": "# Design\n## Context\n## Decision\n", "api.yaml": "name: x\n", "cfg.json": `{"n":2}`})
	require.Equal(t, statusPassed, x.contract(t.Context(), sb).Status)

	put(t, sb, map[string]string{"cfg.json": `{`})
	require.Contains(t, x.contract(t.Context(), sb).Output, "cfg.json: not valid JSON")

	x.spec.Produces = nil
	require.Equal(t, statusSkipped, x.contract(t.Context(), sb).Status)
}

// mockScript fails `test` until the first fix round writes ok.txt.
const mockScript = `nodes:
  impl:
    files: [{path: ok.txt, content: "no"}]
    fixes:
      - files: [{path: ok.txt, content: "yes"}]
`

func agentSpec(t *testing.T, verify string) jobSpec {
	t.Helper()
	return spec(t, `{"taskId":"t","nodeKey":"impl","kind":"agent","agent":{"harness":"mock","prompt":"go"},"verify":`+verify+`}`)
}

func TestVerifyLoopFixesInOneRound(t *testing.T) {
	x, sb, fl := newExec(t, agentSpec(t, `{"enabled":true,"maxFixRounds":2,"commands":{"test":"grep -q yes ok.txt || { echo 'FAIL: ok.txt says no'; exit 3; }"}}`))
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})

	_, err := x.work(t.Context(), sb)
	require.NoError(t, err)
	require.NotNil(t, x.report)
	require.Equal(t, statusPassed, x.report.Result)
	require.Equal(t, 1, x.report.FixRounds)
	statuses := map[string]string{}
	for _, c := range x.report.Checks {
		statuses[c.Name] = c.Status
	}
	require.Equal(t, map[string]string{"build": statusSkipped, "test": statusPassed, "contract": statusSkipped}, statuses)
	x.logs.flush(t.Context(), true)
	require.Contains(t, fl.text("system"), "fix round 1 of 2")
	require.Contains(t, fl.text("stdout"), "FAIL: ok.txt says no")
}

func TestVerifyLoopGivesUp(t *testing.T) {
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":true,"maxFixRounds":0,"commands":{"test":"exit 1"}}`))
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	_, err := x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "verify_failed", te.code)
	require.Equal(t, statusFailed, x.report.Result)
	require.Equal(t, 0, x.report.FixRounds)
	require.Contains(t, failureSummary(x.report.Checks), "## test (exit 1)")
}

func TestVerifyRequiredCheckWithoutCommand(t *testing.T) {
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":true,"checks":["lint"],"commands":{}}`))
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	_, err := x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "check_missing", te.code)
}

func TestProtectedPathModified(t *testing.T) {
	// Checked even when verify is off.
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":false,"protectedPaths":["tests/**"]}`))
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	x.changed = func(context.Context) ([]string, error) { return []string{"ok.txt", "tests/test_a.py"}, nil }
	_, err := x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "protected_path_modified", te.code)
	require.Contains(t, te.msg, "tests/test_a.py")
	require.NotContains(t, te.msg, "ok.txt")

	x.changed = nil
	_, err = x.work(t.Context(), sb)
	require.ErrorAs(t, err, &te)
	require.Equal(t, "runner_error", te.code, "protected paths without a change lister fail closed")
}

func TestTailBuffer(t *testing.T) {
	b := &tailBuffer{max: 4}
	_, _ = b.Write([]byte("abc"))
	_, _ = b.Write([]byte("def"))
	require.Equal(t, "cdef", b.String())
}

func TestVerifyResumeErrorFailsTask(t *testing.T) {
	// A fix round whose resume errors (a bad session id from a stub harness)
	// must fail the task, not loop on.
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":true,"maxFixRounds":3,"commands":{"test":"exit 1"}}`))
	x.r.harnesses["mock"] = badResume{x.r.harnesses["mock"]}
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	_, err := x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "harness_failed", te.code)
}

func TestBudgetRefusalFailsWithBudgetCode(t *testing.T) {
	// ADR 0073: the gateway stopped the agent with the budget spent, so the
	// task fails with the code the engine blocks the node on.
	x, sb, _ := newExec(t, agentSpec(t, `{"enabled":true,"maxFixRounds":3,"commands":{"test":"exit 0"}}`))
	x.r.harnesses["mock"] = budgetStop{x.r.harnesses["mock"]}
	put(t, sb, map[string]string{".bloomery/mock.yaml": mockScript})
	_, err := x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, "budget_exceeded", te.code)
}

type budgetStop struct{ harness.Harness }

func (b budgetStop) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	res, err := b.Harness.Run(ctx, sb, req)
	res.ExitCode, res.BudgetExceeded = 1, true
	return res, err
}

type badResume struct{ harness.Harness }

func (badResume) Resume(context.Context, sandbox.Sandbox, string, harness.RunRequest) (harness.RunResult, error) {
	return harness.RunResult{}, errors.New("session gone")
}

// The checks run in the agent's work tree; what they write there (bytecode,
// coverage, a file they touch) is put back so the commit holds only the
// agent's work, and the agent's own changes stay.
func TestChecksLeaveTheWorkTreeAlone(t *testing.T) {
	ctx := t.Context()
	repo, base := bare(t)
	g := newGit("Bloomery Runner", "runner@bloomery.invalid", "", "")
	ws, err := prepareWorkspace(ctx, g, filepath.Join(t.TempDir(), "task"), repo, "", base, "", "bloomery/run-1")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(ws.Dir, ".gitignore"), []byte("ignored/\nREADME\n"), 0o600))

	x, _, fl := newExec(t, agentSpec(t, `{"enabled":true,"commands":{"test":"mkdir -p __pycache__ ignored && echo x > __pycache__/app.pyc && echo x > ignored/keep && echo changed > README && rm agent-gone.txt"}}`))
	sb, err := x.r.sandbox.Create(ctx, sandbox.Spec{Mounts: []sandbox.Mount{{Source: ws.Dir, Target: WorkspaceMount}}, Workdir: WorkspaceMount})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	x.workTree = ws
	put(t, sb, map[string]string{".bloomery/mock.yaml": `nodes:
  impl:
    files: [{path: app.py, content: "print(1)"}, {path: agent-gone.txt, content: "the agent's"}]
`})

	_, err = x.work(ctx, sb)
	require.NoError(t, err)
	require.Equal(t, statusPassed, x.report.Result)

	require.NoFileExists(t, filepath.Join(ws.Dir, "__pycache__", "app.pyc"), "a file a check added is removed")
	got, err := os.ReadFile(filepath.Join(ws.Dir, "README"))
	require.NoError(t, err)
	require.Equal(t, "hi", string(got), "a tracked file a check changed is put back, even one the .gitignore matches")
	require.FileExists(t, filepath.Join(ws.Dir, "agent-gone.txt"), "a file of the agent's a check removed comes back")
	require.FileExists(t, filepath.Join(ws.Dir, "app.py"), "the agent's work stays")
	require.FileExists(t, filepath.Join(ws.Dir, "ignored", "keep"), "ignored files are never committed and are left alone")

	sha, changed, err := ws.commit(ctx, commitInfo{TaskID: "t", NodeKey: "impl"})
	require.NoError(t, err)
	require.True(t, changed)
	files := gitT(t, ws.Dir, "--git-dir", ws.GitDir, "ls-tree", "-r", "--name-only", sha)
	require.Equal(t, []string{".bloomery/mock.yaml", ".gitignore", "README", "agent-gone.txt", "app.py"}, strings.Fields(files))
	x.logs.flush(ctx, true)
	require.Contains(t, fl.text("system"), "the checks changed 3 file(s)")
}
