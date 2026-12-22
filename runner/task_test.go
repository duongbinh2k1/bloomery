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
	r := &Runner{cfg: Config{CacheDir: t.TempDir()}, sandbox: sandboxprocess.New(sandboxprocess.Config{}), harnesses: map[string]harness.Harness{"mock": harnessmock.New(harnessmock.Config{})}}
	sb, err := r.sandbox.Create(t.Context(), sandbox.Spec{Mounts: []sandbox.Mount{{Source: ws, Target: WorkspaceMount}}, Workdir: WorkspaceMount})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	fl := &fakeLogs{}
	ctx, cancel := context.WithCancel(t.Context())
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(ctx, fl, "t", "l", slog.New(slog.DiscardHandler), nil)}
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
	x.logs.flush(t.Context(), true)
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
		"outputs do not match the schema": {func(s *jobSpec) {
			s.Kind = kindScript
			s.OutputsSchema = map[string]any{"properties": map[string]any{"n": map[string]any{"type": "integer"}}}
			s.Script = &struct {
				Run string `json:"run"`
			}{Run: `mkdir -p .bloomery && echo '{"n": "two"}' > .bloomery/outputs.json`}
		}, "outputs_invalid"},
		"required outputs not written": {func(s *jobSpec) {
			s.Kind = kindScript
			s.OutputsSchema = map[string]any{"required": []any{"n"}}
			s.Script = &struct {
				Run string `json:"run"`
			}{Run: "true"}
		}, "outputs_invalid"},
		"unknown harness": {func(s *jobSpec) {
			s.Kind = kindAgent
			s.Agent = &agentSection{Harness: "claude-code"}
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
	spec.Agent = &agentSection{Harness: "mock", Prompt: "hello"}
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
	built   []sandbox.TemplateSpec
	removed []sandbox.TemplateRef
	inUse   error // what RemoveTemplate fails with
}

func (b *builder) RemoveTemplate(_ context.Context, ref sandbox.TemplateRef) error {
	if b.inUse == nil {
		b.removed = append(b.removed, ref)
	}
	return b.inUse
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
	sb, err := x.sandbox(t.Context(), t.TempDir(), true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	require.True(t, x.baked)
	require.Equal(t, []sandbox.TemplateSpec{{Name: "py", Image: "python:3.12", Setup: []string{"exit 9"}}}, b.built)
	_, err = x.work(t.Context(), sb)
	require.NoError(t, err, "the failing setup step was baked into the image, not run again")
}

func TestSystemPromptUntrustedNote(t *testing.T) {
	plain := (&agentSection{}).systemPrompt(" k", " l")
	require.Equal(t, systemPrompt+" k l", plain)
	// The sandbox has no .git: the agent learns what gets committed from
	// the prompt alone, or leaves node_modules behind (examples/real-run/oss).
	require.Contains(t, plain, "unless the repository's .gitignore excludes it")
	marked := (&agentSection{UntrustedInput: true}).systemPrompt(" k")
	require.Equal(t, systemPrompt+untrustedNote+" k", marked)
	require.Contains(t, marked, "<untrusted-input>")
}

// The media type of an artifact does not depend on the runner's host.
func TestMediaType(t *testing.T) {
	for p, want := range map[string]string{
		"docs/spec.md": "text/markdown; charset=utf-8", "docs/NOTES.MD": "text/markdown; charset=utf-8",
		"api.yaml": "application/yaml", "c.yml": "application/yaml", "report.json": "application/json",
		"plan.txt": "text/plain; charset=utf-8", "chart.png": "image/png", "blob": "",
	} {
		require.Equal(t, want, mediaType(p), p)
	}
}

// schemaHarness records what Prepare received and answers with outputs of
// its own, as a harness that holds the final answer to the schema does.
type schemaHarness struct {
	harness.Harness
	got     harness.Config
	prompt  string
	answers map[string]any
}

func (s *schemaHarness) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	s.got = cfg
	return s.Harness.Prepare(ctx, sb, cfg)
}

func (s *schemaHarness) Run(_ context.Context, _ sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	s.prompt = req.SystemPrompt
	return harness.RunResult{Outputs: s.answers}, nil
}

func TestOutputsSchemaReachesTheHarness(t *testing.T) {
	x, sb, _ := newExec(t, spec(t, `{"taskId":"t","nodeKey":"impl","kind":"agent","agent":{"harness":"mock","prompt":"go"},
		"outputsSchema":{"type":"object","required":["summary"]}}`))
	h := &schemaHarness{Harness: x.r.harnesses["mock"], answers: map[string]any{"summary": "from the harness"}}
	x.r.harnesses["mock"] = h
	put(t, sb, map[string]string{".bloomery/outputs.json": `{"summary":"from the file"}`})
	out, err := x.work(t.Context(), sb)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"type": "object", "required": []any{"summary"}}, h.got.OutputsSchema)
	require.Equal(t, map[string]any{"summary": "from the harness"}, out.outputs)
	require.Contains(t, h.prompt, `"required": [`, "every agent sees the schema, whatever its harness does with it")

	// The harness's answer is held to the schema too, not only the file.
	h.answers = map[string]any{"other": 1.0}
	_, err = x.work(t.Context(), sb)
	var te *taskError
	require.ErrorAs(t, err, &te)
	require.Equal(t, errOutputsInvalid, te.code)
	require.Contains(t, te.msg, "missing property 'summary'")
}
