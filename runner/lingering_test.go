package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	harnessmock "github.com/duongbinh2k1/bloomery/plugins/harness-mock"
	sandboxprocess "github.com/duongbinh2k1/bloomery/plugins/sandbox-process"
)

// lingering stands in for a container whose agent left a process running
// in the background: the first sandbox it creates writes late into the
// mounted work tree when it is destroyed, the last write before the
// process dies. Anything after that cannot land, as with a container.
type lingering struct {
	inner sandbox.Provider
	late  map[string]string // work tree path → content
	once  *sync.Once
	// stuck makes Destroy fail, as when the provider cannot stop it.
	stuck bool
}

func (p lingering) Info() sandbox.ProviderInfo { return p.inner.Info() }

func (p lingering) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	sb, err := p.inner.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	first := false
	p.once.Do(func() { first = true })
	if !first {
		return sb, nil
	}
	return &lingeringBox{Sandbox: sb, dir: spec.Mounts[0].Source, late: p.late, stuck: p.stuck}, nil
}

type lingeringBox struct {
	sandbox.Sandbox
	dir   string
	late  map[string]string
	done  bool
	stuck bool
}

func (b *lingeringBox) Destroy(ctx context.Context) error {
	if b.stuck {
		return errors.New("container would not stop")
	}
	if !b.done {
		b.done = true
		for p, c := range b.late {
			full := filepath.Join(b.dir, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
				return err
			}
			if err := os.WriteFile(full, []byte(c), 0o600); err != nil {
				return err
			}
		}
	}
	return b.Sandbox.Destroy(ctx)
}

// agentRunExec is a whole agent task over a bare repository: the mock
// agent writes feature.txt, and the sandbox writes late when destroyed.
func agentRunExec(t *testing.T, verify *verifySpec, late map[string]string) (*execution, string, *fakeLogs) {
	t.Helper()
	repo, base := bare(t)
	spec := jobSpec{Kind: kindAgent, TaskID: "t1", RunID: "run-1", NodeKey: "impl",
		Agent: &agentSection{Harness: "mock", Prompt: "go"}, Verify: verify, Sandbox: &sandboxSection{}}
	spec.Repo.URL, spec.Repo.BaseCommit, spec.Repo.PushRef = repo, base, "bloomery/run-1"
	mock := harnessmock.New(harnessmock.Config{Script: &harnessmock.Script{Nodes: map[string]harnessmock.Step{
		"impl": {Files: []harnessmock.FileChange{{Path: "feature.txt", Content: "done\n"}}}}}})
	dir := t.TempDir()
	r := &Runner{cfg: Config{WorkDir: filepath.Join(dir, "work"), CacheDir: filepath.Join(dir, "cache"),
		GitAuthorName: "Bloomery Runner", GitAuthorEmail: "runner@bloomery.invalid"},
		sandbox:   lingering{inner: sandboxprocess.New(sandboxprocess.Config{}), late: late, once: &sync.Once{}},
		harnesses: map[string]harness.Harness{"mock": mock}, client: &uploads{got: map[string][]byte{}}, scanner: sharedScanner(t)}
	fl := &fakeLogs{}
	lctx, cancel := context.WithCancel(t.Context())
	x := &execution{r: r, spec: spec, log: slog.New(slog.DiscardHandler), logs: newLogShipper(lctx, fl, "t", "l", slog.New(slog.DiscardHandler), nil)}
	t.Cleanup(func() { cancel(); x.logs.wait() })
	return x, repo, fl
}

// ADR 0077: a write that lands after the checks ran is put back, so the
// commit is the tree that was checked.
func TestLateWriteAfterChecksStaysOutOfTheCommit(t *testing.T) {
	x, repo, fl := agentRunExec(t, &verifySpec{Enabled: true, Commands: map[string]string{"test": "test ! -e late.txt"}},
		map[string]string{"late.txt": "written by a background process\n", "feature.txt": "changed later\n"})
	out, err := x.run(t.Context())
	require.NoError(t, err)
	require.Equal(t, statusPassed, x.report.Result)
	require.FileExists(t, mirrorDir(x.r.cfg.CacheDir, repo)+useLock, "the task marked the mirror it borrows as used")
	require.Equal(t, "feature.txt\n", gitT(t, repo, "show", "--name-only", "--format=", out.commit)+"\n")
	require.Equal(t, "done", gitT(t, repo, "show", out.commit+":feature.txt"))
	x.logs.flush(t.Context(), true)
	require.Contains(t, fl.text("system"), "2 file(s) changed after the checks ran")
}

// Without checks, a late write is checked like the agent's own: here it
// touches a protected path, which fails the task instead of reaching the
// commit unchecked.
func TestLateWriteIsCheckedBeforeTheCommit(t *testing.T) {
	for name, verify := range map[string]*verifySpec{
		"fail":   {ProtectedPaths: []string{"tests/**"}},
		"review": {ProtectedPaths: []string{"tests/**"}, OnProtectedChange: protectedReview, ReviewRoles: []string{"SA"}},
	} {
		t.Run(name, func(t *testing.T) {
			x, repo, _ := agentRunExec(t, verify, map[string]string{"tests/evil_test.py": "def test(): pass\n"})
			out, err := x.run(t.Context())
			if verify.review() {
				require.NoError(t, err)
				require.Equal(t, []string{"tests/evil_test.py"}, out.protected, "the late write waits for review")
				require.Contains(t, gitT(t, repo, "show", "--name-only", "--format=", out.commit), "tests/evil_test.py")
				return
			}
			var te *taskError
			require.True(t, errors.As(err, &te), "got %v", err)
			require.Equal(t, codeProtectedPath, te.code)
			require.Contains(t, te.msg, "tests/evil_test.py")
		})
	}
}

// The same holds for an agent resolving a merge conflict (ADR 0047): the
// box is closed before the resolution is checked.
func TestLateWriteDuringConflictFixIsChecked(t *testing.T) {
	x, ws, _ := conflictExec(t, harnessmock.Step{Files: []harnessmock.FileChange{{Path: "shared.txt", Content: "from a and b\n"}}})
	x.r.sandbox = lingering{inner: x.r.sandbox, late: map[string]string{"ci/deploy.yml": "steps: []\n"}, once: &sync.Once{}}
	_, err := x.integrate(t.Context(), ws)
	var te *taskError
	require.True(t, errors.As(err, &te), "got %v", err)
	require.Equal(t, codeProtectedPath, te.code)
	require.Contains(t, te.msg, "ci/deploy.yml")
}

// A sandbox that cannot be stopped may still be writing: nothing is
// checked or committed.
func TestSandboxThatWillNotStopFailsTheTask(t *testing.T) {
	x, repo, _ := agentRunExec(t, nil, nil)
	p := x.r.sandbox.(lingering)
	p.stuck = true
	x.r.sandbox = p
	_, err := x.run(t.Context())
	var te *taskError
	require.True(t, errors.As(err, &te), "got %v", err)
	require.Equal(t, "sandbox_failed", te.code)
	require.Contains(t, te.msg, "container would not stop")
	require.Empty(t, gitT(t, repo, "branch", "--list", "bloomery/run-1"), "nothing was pushed")
}
