package harnessmock

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

func box(t *testing.T) (sandbox.Sandbox, string) {
	t.Helper()
	ws := t.TempDir()
	sb, err := sandboxprocess.New(sandboxprocess.Config{}).Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: ws, Target: "/workspace"}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	return sb, ws
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

func TestWorkspaceScript(t *testing.T) {
	sb, ws := box(t)
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".bloomery"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "old.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ScriptFile), []byte(`
nodes:
  implement:
    files:
      - {path: src/add.py, content: "def add(a, b):\n    return a + b\n"}
      - {path: old.txt, delete: true}
      - {path: run.sh, content: "#!/bin/sh\necho {{node}}\n", mode: 0o755}
    commands: ["./run.sh"]
    outputs: {summary: added}
    costUsd: 0.25
default:
  exitCode: 3
`), 0o644))
	var out bytes.Buffer
	res, err := New(Config{}).Run(t.Context(), sb, harness.RunRequest{Prompt: "Add add()", TaskID: "t1", NodeKey: "implement", Stdout: &out})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.Equal(t, "mock:implement:0", res.SessionID)
	require.InDelta(t, 0.25, res.Usage.CostUSD, 1e-9)
	require.Equal(t, map[string]any{"summary": "added"}, res.Outputs)
	require.Contains(t, read(t, filepath.Join(ws, "src/add.py")), "return a + b")
	require.NoFileExists(t, filepath.Join(ws, "old.txt"))
	require.JSONEq(t, `{"summary":"added"}`, read(t, filepath.Join(ws, harness.OutputsFile)))
	require.Contains(t, out.String(), "implement\n", "commands run in the sandbox")

	res, err = New(Config{}).Run(t.Context(), sb, harness.RunRequest{NodeKey: "other"})
	require.NoError(t, err)
	require.Equal(t, 3, res.ExitCode, "default step")
}

func TestConfigScriptAndFallback(t *testing.T) {
	sb, ws := box(t)
	h := New(Config{Script: &Script{Nodes: map[string]Step{"a": {Commands: []string{"exit 4"}}}}})
	res, err := h.Run(t.Context(), sb, harness.RunRequest{NodeKey: "a"})
	require.NoError(t, err)
	require.Equal(t, 4, res.ExitCode, "a failing command fails the run")

	_, err = h.Run(t.Context(), sb, harness.RunRequest{NodeKey: "b", Prompt: "Write the spec"})
	require.NoError(t, err)
	require.Equal(t, "# b\n\nWrite the spec\n", read(t, filepath.Join(ws, "bloomery-mock/b.md")))
}

func TestRejectsBadScripts(t *testing.T) {
	sb, ws := box(t)
	for _, bad := range []string{"../x", "/etc/x", ".git/config", "."} {
		h := New(Config{Script: &Script{Default: &Step{Files: []FileChange{{Path: bad, Content: "x"}}}}})
		_, err := h.Run(t.Context(), sb, harness.RunRequest{NodeKey: "n"})
		require.ErrorContains(t, err, "must be relative", bad)
	}
	h := New(Config{Script: &Script{Default: &Step{Sleep: "soon"}}})
	_, err := h.Run(t.Context(), sb, harness.RunRequest{NodeKey: "n"})
	require.ErrorContains(t, err, "sleep")

	h = New(Config{Script: &Script{Default: &Step{Sleep: "10s"}}})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = h.Run(ctx, sb, harness.RunRequest{NodeKey: "n"})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".bloomery"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ScriptFile), []byte("nodes: {a: {typo: 1}}"), 0o644))
	_, err = New(Config{}).Run(t.Context(), sb, harness.RunRequest{NodeKey: "a"})
	require.ErrorContains(t, err, "field typo not found")
}

func TestResumeAppliesFixesInOrder(t *testing.T) {
	ctx := t.Context()
	sb, _ := box(t)
	script := `nodes:
  impl:
    files: [{path: a.txt, content: "v0"}]
    fixes:
      - files: [{path: a.txt, content: "v1 {{round}} {{prompt}}"}]
        costUsd: 0.5
`
	require.NoError(t, sb.PutFiles(ctx, []sandbox.File{{Path: ScriptFile, Data: []byte(script)}}))
	h := New(Config{})
	require.True(t, h.Info().SupportsResume)
	res, err := h.Run(ctx, sb, harness.RunRequest{NodeKey: "impl", TaskID: "t"})
	require.NoError(t, err)

	res, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "tests failed"})
	require.NoError(t, err)
	require.Equal(t, "mock:impl:1", res.SessionID)
	require.InDelta(t, 0.5, res.Usage.CostUSD, 1e-9)
	files, err := sb.GetFiles(ctx, []string{"a.txt"})
	require.NoError(t, err)
	require.Equal(t, "v1 1 tests failed", string(files[0].Data))

	// Past the last fix: nothing changes.
	res, err = h.Resume(ctx, sb, res.SessionID, harness.RunRequest{Prompt: "still failing"})
	require.NoError(t, err)
	require.Equal(t, "mock:impl:2", res.SessionID)
	files, err = sb.GetFiles(ctx, []string{"a.txt"})
	require.NoError(t, err)
	require.Equal(t, "v1 1 tests failed", string(files[0].Data))

	_, err = h.Resume(ctx, sb, "other-session", harness.RunRequest{})
	require.ErrorContains(t, err, "not a mock session id")
}

func TestPickForeachChild(t *testing.T) {
	s := &Script{Nodes: map[string]Step{"build": {Outputs: map[string]any{"n": "any"}}, "build[1]": {Outputs: map[string]any{"n": "one"}}}}
	st, ok := pick(s, "build[1]")
	require.True(t, ok)
	require.Equal(t, "one", st.Outputs["n"])
	st, ok = pick(s, "build[0]")
	require.True(t, ok)
	require.Equal(t, "any", st.Outputs["n"])
	_, ok = pick(s, "other[0]")
	require.False(t, ok)
}
