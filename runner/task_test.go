package runner

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	harnessmock "github.com/duongbinh2k1/bloomery/plugins/harness-mock"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

type fakeLogs struct {
	mu     sync.Mutex
	chunks []*bloomeryv1.LogChunk
}

func (f *fakeLogs) StreamLogs(_ context.Context, req *connect.Request[bloomeryv1.StreamLogsRequest]) (*connect.Response[bloomeryv1.StreamLogsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chunks = append(f.chunks, req.Msg.GetChunks()...)
	return connect.NewResponse(&bloomeryv1.StreamLogsResponse{}), nil
}

func (f *fakeLogs) text(stream string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s string
	for _, c := range f.chunks {
		if c.GetStream() == stream {
			s += string(c.GetData())
		}
	}
	return s
}

// newExec builds an execution over a process sandbox with ws as workspace.
func newExec(t *testing.T, spec jobSpec) (*execution, sandbox.Sandbox, *fakeLogs) {
	t.Helper()
	ws := t.TempDir()
	r := &Runner{sandbox: sandboxprocess.New(sandboxprocess.Config{}), harnesses: map[string]harness.Harness{"mock": harnessmock.New(harnessmock.Config{})}}
	sb, err := r.sandbox.Create(t.Context(), sandbox.Spec{Mounts: []sandbox.Mount{{Source: ws, Target: WorkspaceMount}}, Workdir: WorkspaceMount})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	fl := &fakeLogs{}
	ctx, cancel := context.WithCancel(t.Context())
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(ctx, fl, "t", "l", slog.New(slog.DiscardHandler))}
	t.Cleanup(func() { cancel(); x.logs.wait() })
	return x, sb, fl
}

func TestWorkScriptAndOutputs(t *testing.T) {
	spec := jobSpec{Kind: kindScript, TaskID: "t1"}
	spec.Script = &struct {
		Run string `json:"run"`
	}{Run: `mkdir -p .bloomery && echo '{"n": 2}' > .bloomery/outputs.json && echo built`}
	x, sb, fl := newExec(t, spec)
	out, err := x.work(t.Context(), sb)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"n": 2.0}, out.outputs)
	x.logs.flush(t.Context())
	require.Contains(t, fl.text("stdout"), "built")
}

func TestWorkFailures(t *testing.T) {
	cases := map[string]struct {
		spec func(*jobSpec)
		code string
	}{
		"script exits non-zero": {func(s *jobSpec) {
			s.Kind = kindScript
			s.Script = &struct {
				Run string `json:"run"`
			}{Run: "exit 3"}
		}, "script_failed"},
		"script without run": {func(s *jobSpec) { s.Kind = kindScript }, "invalid_jobspec"},
		"setup fails": {func(s *jobSpec) {
			s.Kind = kindScript
			s.Sandbox = &sandboxSection{Setup: []string{"false"}}
		}, "setup_failed"},
		"bad outputs file": {func(s *jobSpec) {
			s.Kind = kindScript
			s.Script = &struct {
				Run string `json:"run"`
			}{Run: "mkdir -p .bloomery && echo nope > .bloomery/outputs.json"}
		}, "outputs_invalid"},
		"unknown harness": {func(s *jobSpec) {
			s.Kind = kindAgent
			s.Agent = &struct {
				Harness      string   `json:"harness"`
				Model        string   `json:"model"`
				MaxTurns     int      `json:"maxTurns"`
				AllowedTools []string `json:"allowedTools"`
				Prompt       string   `json:"prompt"`
			}{Harness: "claude-code"}
		}, "unsupported"},
		"agent without section": {func(s *jobSpec) { s.Kind = kindAgent }, "invalid_jobspec"},
		"unknown kind":          {func(s *jobSpec) { s.Kind = "integrate" }, "unsupported"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var spec jobSpec
			tc.spec(&spec)
			x, sb, _ := newExec(t, spec)
			_, err := x.work(t.Context(), sb)
			var te *taskError
			require.ErrorAs(t, err, &te)
			require.Equal(t, tc.code, te.code, te.Error())

			res := x.result(outcome{commit: "abc"}, err)
			require.False(t, res.GetSucceeded())
			require.Equal(t, tc.code, res.GetErrorCode())
			require.Empty(t, res.GetCommitSha(), "a failed task reports no commit")
		})
	}
}

func TestWorkAgentWithMockHarness(t *testing.T) {
	var spec jobSpec
	spec.Kind, spec.NodeKey = kindAgent, "impl"
	spec.Agent = &struct {
		Harness      string   `json:"harness"`
		Model        string   `json:"model"`
		MaxTurns     int      `json:"maxTurns"`
		AllowedTools []string `json:"allowedTools"`
		Prompt       string   `json:"prompt"`
	}{Harness: "mock", Prompt: "hello"}
	x, sb, _ := newExec(t, spec)
	out, err := x.work(t.Context(), sb)
	require.NoError(t, err)
	files, err := sb.GetFiles(t.Context(), []string{"bloomery-mock/impl.md"})
	require.NoError(t, err)
	require.Contains(t, string(files[0].Data), "hello")
	res := x.result(out, nil)
	require.True(t, res.GetSucceeded())
}

// builder wraps the process provider with a TemplateBuilder that records
// what it was asked to build.
type builder struct {
	sandbox.Provider
	built []sandbox.TemplateSpec
}

func (b *builder) BuildTemplate(_ context.Context, s sandbox.TemplateSpec, _ io.Writer) (sandbox.TemplateRef, error) {
	b.built = append(b.built, s)
	return sandbox.TemplateRef{Name: s.Name, Image: "baked:" + s.Name}, nil
}

func TestTemplateSetupIsBakedWhenTheProviderBuilds(t *testing.T) {
	var spec jobSpec
	spec.TaskID, spec.Kind = "t", kindScript
	spec.Script = &struct {
		Run string `json:"run"`
	}{Run: "true"}
	spec.Sandbox = &sandboxSection{Template: "py", Image: "python:3.12", Setup: []string{"exit 9"}}
	x, _, _ := newExec(t, spec)
	b := &builder{Provider: x.r.sandbox}
	x.r.sandbox = b
	sb, err := x.sandbox(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	require.True(t, x.baked)
	require.Equal(t, []sandbox.TemplateSpec{{Name: "py", Image: "python:3.12", Setup: []string{"exit 9"}}}, b.built)
	_, err = x.work(t.Context(), sb)
	require.NoError(t, err, "the failing setup step was baked into the image, not run again")
}
