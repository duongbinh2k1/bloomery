// Package sandboxprocess is the builtin `process` sandbox provider (DESIGN
// §13.2): a private directory, a clean environment and its own process
// group. It is for development and tests only. It does not enforce egress
// or resource limits, which is why it advertises the weakest isolation
// level and attestations record `isolation: process`. It cannot enforce
// read-only mounts either, so it refuses them rather than hand out a
// writable directory the caller believes is read-only. Destroy kills the
// commands still running; a process a finished command left in the
// background, or one that called setsid, outlives it (ADR 0077).
//
// It may only import pkg/.
package sandboxprocess

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the provider's registered name.
const Name = "process"

func init() {
	sandbox.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (sandbox.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c), nil
	})
}

// Config configures the provider.
type Config struct {
	// BaseDir holds sandbox directories; empty means the system temp dir.
	BaseDir string `json:"baseDir,omitempty"`
	// Path is the PATH commands see; empty means the runner's own PATH
	// (tools such as git and python live there; PATH is not a secret).
	Path string `json:"path,omitempty"`
}

// Provider creates process sandboxes.
type Provider struct{ cfg Config }

// New returns a provider.
func New(cfg Config) *Provider { return &Provider{cfg: cfg} }

// Info implements sandbox.Provider.
func (p *Provider) Info() sandbox.ProviderInfo {
	return sandbox.ProviderInfo{Name: Name, Isolation: sandbox.IsolationProcess}
}

// Create implements sandbox.Provider.
func (p *Provider) Create(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	for _, m := range spec.Mounts {
		if m.ReadOnly {
			return nil, fmt.Errorf("process sandbox: cannot make mount %s read-only; use a container sandbox: %w", m.Target, sandbox.ErrNotSupported)
		}
		if !filepath.IsAbs(m.Source) || !path.IsAbs(m.Target) {
			return nil, fmt.Errorf("process sandbox: mount %s → %s must use absolute paths", m.Source, m.Target)
		}
		if st, err := os.Stat(m.Source); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("process sandbox: mount source %s is not a directory", m.Source)
		}
	}
	root, err := os.MkdirTemp(p.cfg.BaseDir, "bloomery-sbx-")
	if err != nil {
		return nil, fmt.Errorf("process sandbox: %w", err)
	}
	// Resolve symlinks (macOS /var → /private/var) so escape checks compare
	// real paths.
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, fmt.Errorf("process sandbox: %w", err)
	}
	sb := &box{id: filepath.Base(root), root: root, spec: spec, running: map[*exec.Cmd]struct{}{}}
	if spec.Timeout > 0 {
		sb.deadline = time.Now().Add(spec.Timeout)
	}
	for _, m := range spec.Mounts {
		src, err := filepath.EvalSymlinks(m.Source)
		if err != nil {
			_ = os.RemoveAll(root)
			return nil, fmt.Errorf("process sandbox: %w", err)
		}
		sb.mounts = append(sb.mounts, mount{target: path.Clean(m.Target), source: src})
	}
	if sb.workdir = path.Clean(spec.Workdir); spec.Workdir == "" {
		sb.workdir = "/"
	}
	for _, d := range []string{"home", "tmp", "rootfs"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			_ = os.RemoveAll(root)
			return nil, fmt.Errorf("process sandbox: %w", err)
		}
	}
	wd, err := sb.hostPath(sb.workdir)
	if err == nil {
		err = os.MkdirAll(wd, 0o755)
	}
	if err != nil {
		_ = os.RemoveAll(root)
		return nil, fmt.Errorf("process sandbox: workdir: %w", err)
	}
	sb.envPath = p.cfg.Path
	if sb.envPath == "" {
		sb.envPath = os.Getenv("PATH")
	}
	return sb, nil
}

type mount struct{ target, source string }

type box struct {
	id, root, workdir, envPath string
	spec                       sandbox.Spec
	mounts                     []mount
	deadline                   time.Time

	mu        sync.Mutex
	destroyed bool
	running   map[*exec.Cmd]struct{}
}

func (b *box) ID() string { return b.id }

// hostPath maps a sandbox path to a host path. The path is cleaned as an
// absolute sandbox path first, so `..` can never climb above the sandbox
// root: it maps into a mount or into the private rootfs.
func (b *box) hostPath(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("invalid path %q", p)
	}
	if !path.IsAbs(p) {
		p = path.Join(b.workdir, p)
	}
	p = path.Clean(p)
	best := -1
	for i, m := range b.mounts {
		if (p == m.target || strings.HasPrefix(p, strings.TrimSuffix(m.target, "/")+"/")) &&
			(best < 0 || len(m.target) > len(b.mounts[best].target)) {
			best = i
		}
	}
	if best >= 0 {
		m := b.mounts[best]
		return filepath.Join(m.source, filepath.FromSlash(strings.TrimPrefix(p, m.target))), nil
	}
	return filepath.Join(b.root, "rootfs", filepath.FromSlash(p)), nil
}

// within checks that host path h, after resolving symlinks in its existing
// prefix, is still inside the sandbox root or a mount source.
func (b *box) within(h string) error {
	real, err := realPrefix(h)
	if err != nil {
		return err
	}
	allowed := []string{b.root}
	for _, m := range b.mounts {
		allowed = append(allowed, m.source)
	}
	for _, a := range allowed {
		if real == a || strings.HasPrefix(real, a+string(filepath.Separator)) {
			return nil
		}
	}
	return fmt.Errorf("path %s escapes the sandbox", h)
}

// realPrefix resolves symlinks in the longest existing prefix of p.
func realPrefix(p string) (string, error) {
	rest := ""
	for cur := p; ; {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func (b *box) checkAlive() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed {
		return fmt.Errorf("process sandbox %s: destroyed", b.id)
	}
	return nil
}

func (b *box) env(extra map[string]string) []string {
	env := map[string]string{
		"PATH":   b.envPath,
		"HOME":   filepath.Join(b.root, "home"),
		"TMPDIR": filepath.Join(b.root, "tmp"),
		"LANG":   "C.UTF-8",
	}
	for k, v := range b.spec.Env {
		env[k] = v
	}
	for k, v := range extra {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// Exec implements sandbox.Sandbox.
func (b *box) Exec(ctx context.Context, req sandbox.ExecRequest) (sandbox.ExecResult, error) {
	if len(req.Cmd) == 0 {
		return sandbox.ExecResult{}, errors.New("process sandbox: empty command")
	}
	if err := b.checkAlive(); err != nil {
		return sandbox.ExecResult{}, err
	}
	dir := req.Dir
	if dir == "" {
		dir = b.workdir
	}
	hdir, err := b.hostPath(dir)
	if err != nil {
		return sandbox.ExecResult{}, fmt.Errorf("process sandbox: %w", err)
	}
	if err := b.within(hdir); err != nil {
		return sandbox.ExecResult{}, fmt.Errorf("process sandbox: %w", err)
	}

	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, req.Timeout)
	}
	defer cancel()
	if !b.deadline.IsZero() {
		var c2 context.CancelFunc
		runCtx, c2 = context.WithDeadline(runCtx, b.deadline)
		defer c2()
	}

	cmd := exec.CommandContext(runCtx, req.Cmd[0], req.Cmd[1:]...) //nolint:gosec // running commands is the point
	cmd.Dir = hdir
	cmd.Env = b.env(req.Env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = req.Stdin, req.Stdout, req.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	if err := b.track(cmd); err != nil {
		return sandbox.ExecResult{}, err
	}
	err = cmd.Wait()
	b.untrack(cmd)
	res := sandbox.ExecResult{Duration: time.Since(start), ExitCode: -1}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		return res, fmt.Errorf("process sandbox: %w", ctx.Err())
	}
	if runCtx.Err() != nil {
		res.TimedOut = true
		return res, nil
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return res, fmt.Errorf("process sandbox: run %s: %w", req.Cmd[0], err)
	}
	return res, nil
}

// track starts cmd under the lock so Destroy cannot miss it.
func (b *box) track(cmd *exec.Cmd) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed {
		return fmt.Errorf("process sandbox %s: destroyed", b.id)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("process sandbox: start %s: %w", cmd.Path, err)
	}
	b.running[cmd] = struct{}{}
	return nil
}

func (b *box) untrack(cmd *exec.Cmd) {
	b.mu.Lock()
	delete(b.running, cmd)
	b.mu.Unlock()
}

func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("kill process group: %w", err)
	}
	return nil
}

// PutFiles implements sandbox.Sandbox.
func (b *box) PutFiles(_ context.Context, files []sandbox.File) error {
	if err := b.checkAlive(); err != nil {
		return err
	}
	for _, f := range files {
		h, err := b.hostPath(f.Path)
		if err != nil {
			return fmt.Errorf("process sandbox: %w", err)
		}
		// Check the parent before creating anything: MkdirAll would follow
		// a symlinked directory out of the sandbox. The file itself may be a
		// symlink; writeFile replaces it instead of following it.
		if err := b.within(filepath.Dir(h)); err != nil {
			return fmt.Errorf("process sandbox: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(h), 0o755); err != nil {
			return fmt.Errorf("process sandbox: %w", err)
		}
		if err := b.within(filepath.Dir(h)); err != nil {
			return fmt.Errorf("process sandbox: %w", err)
		}
		mode := f.Mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := writeFile(h, f.Data, mode); err != nil {
			return fmt.Errorf("process sandbox: write %s: %w", f.Path, err)
		}
	}
	return nil
}

// writeFile replaces h without following a symlink at h itself.
func writeFile(h string, data []byte, mode fs.FileMode) error {
	if st, err := os.Lstat(h); err == nil && st.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(h); err != nil {
			return err
		}
	}
	if err := os.WriteFile(h, data, mode); err != nil {
		return err
	}
	return os.Chmod(h, mode)
}

// GetFiles implements sandbox.Sandbox.
func (b *box) GetFiles(_ context.Context, paths []string) ([]sandbox.File, error) {
	if err := b.checkAlive(); err != nil {
		return nil, err
	}
	out := make([]sandbox.File, 0, len(paths))
	for _, p := range paths {
		h, err := b.hostPath(p)
		if err != nil {
			return nil, fmt.Errorf("process sandbox: %w", err)
		}
		if err := b.within(h); err != nil {
			return nil, fmt.Errorf("process sandbox: %w", err)
		}
		st, err := os.Stat(h)
		if err != nil {
			return nil, fmt.Errorf("process sandbox: %s: %w", p, err)
		}
		data, err := os.ReadFile(h)
		if err != nil {
			return nil, fmt.Errorf("process sandbox: %s: %w", p, err)
		}
		out = append(out, sandbox.File{Path: p, Mode: st.Mode().Perm(), Data: data})
	}
	return out, nil
}

// Snapshot implements sandbox.Sandbox.
func (b *box) Snapshot(context.Context) (sandbox.SnapshotRef, error) {
	return sandbox.SnapshotRef{}, sandbox.ErrNotSupported
}

// Pause implements sandbox.Sandbox.
func (b *box) Pause(context.Context) error { return sandbox.ErrNotSupported }

// Resume implements sandbox.Sandbox.
func (b *box) Resume(context.Context) error { return sandbox.ErrNotSupported }

// Destroy implements sandbox.Sandbox: kills running commands and removes the
// private directory. Mounted host directories are left alone.
func (b *box) Destroy(context.Context) error {
	b.mu.Lock()
	if b.destroyed {
		b.mu.Unlock()
		return nil
	}
	b.destroyed = true
	for cmd := range b.running {
		_ = killGroup(cmd)
	}
	b.mu.Unlock()
	if err := os.RemoveAll(b.root); err != nil {
		return fmt.Errorf("process sandbox: destroy: %w", err)
	}
	return nil
}
