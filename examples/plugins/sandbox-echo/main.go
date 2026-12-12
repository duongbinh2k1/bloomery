//go:build unix

// Command sandbox-echo is an example out-of-process plugin (DESIGN §23.2):
// a minimal process-level SandboxProvider served over gRPC with
// grpcadapter.Serve. It uses only pkg/ and passes the sandbox conformance
// suite:
//
//	go build -o /tmp/sandbox-echo ./examples/plugins/sandbox-echo
//	go test ./conformance/sandbox -run TestExternalPlugin -args -plugin=/tmp/sandbox-echo
//
// Like the builtin process sandbox it isolates nothing but the environment
// and file paths; it exists to show the plugin protocol.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func main() {
	grpcadapter.Serve(func(_ context.Context, cfg plugin.Config, _ plugin.Host) (sandbox.Provider, error) {
		var c struct{}
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return provider{}, nil
	})
}

type provider struct{}

func (provider) Info() sandbox.ProviderInfo {
	return sandbox.ProviderInfo{Name: "echo", Isolation: sandbox.IsolationProcess}
}

func (provider) Create(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	for _, m := range spec.Mounts {
		if m.ReadOnly { // nothing here could enforce it
			return nil, fmt.Errorf("read-only mount %s: %w", m.Target, sandbox.ErrNotSupported)
		}
	}
	root, err := os.MkdirTemp("", "sandbox-echo-")
	if err != nil {
		return nil, fmt.Errorf("create sandbox root: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "home"), 0o700); err != nil {
		return nil, fmt.Errorf("create home: %w", err)
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	sb := &box{id: "echo-" + hex.EncodeToString(b), root: root, spec: spec}
	if sb.spec.Workdir == "" {
		sb.spec.Workdir = "/"
	}
	if spec.Timeout > 0 {
		sb.deadline = time.Now().Add(spec.Timeout)
	}
	return sb, nil
}

type box struct {
	id       string
	root     string
	spec     sandbox.Spec
	deadline time.Time

	mu        sync.Mutex
	destroyed bool
}

func (b *box) ID() string { return b.id }

// host maps a sandbox path to a host path: mount targets go to their
// source, everything else under the sandbox root. Paths are cleaned as
// absolute sandbox paths first, so ".." cannot leave the root or a mount.
func (b *box) host(p string) string {
	if !path.IsAbs(p) {
		p = path.Join(b.spec.Workdir, p)
	}
	p = path.Clean(p)
	for _, m := range b.spec.Mounts {
		t := path.Clean(m.Target)
		if p == t || strings.HasPrefix(p, t+"/") {
			return filepath.Join(m.Source, filepath.FromSlash(strings.TrimPrefix(p, t)))
		}
	}
	return filepath.Join(b.root, filepath.FromSlash(p))
}

func (b *box) live() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed {
		return errors.New("sandbox destroyed")
	}
	return nil
}

func (b *box) Exec(ctx context.Context, req sandbox.ExecRequest) (sandbox.ExecResult, error) {
	if err := b.live(); err != nil {
		return sandbox.ExecResult{}, err
	}
	if len(req.Cmd) == 0 {
		return sandbox.ExecResult{}, errors.New("empty command")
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
	dir := req.Dir
	if dir == "" {
		dir = b.spec.Workdir
	}
	cmd := exec.CommandContext(runCtx, req.Cmd[0], req.Cmd[1:]...) //nolint:gosec // running commands is the point
	cmd.Dir = b.host(dir)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + filepath.Join(b.root, "home")}
	for _, env := range []map[string]string{b.spec.Env, req.Env} {
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = req.Stdin, req.Stdout, req.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	start := time.Now()
	err := cmd.Run()
	res := sandbox.ExecResult{Duration: time.Since(start)}
	if ctx.Err() != nil {
		return res, fmt.Errorf("exec: %w", ctx.Err())
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitCode()
		if res.ExitCode < 0 {
			res.ExitCode = 137
		}
	case runCtx.Err() != nil:
		res.ExitCode = 137
	default:
		return res, fmt.Errorf("exec: %w", err)
	}
	res.TimedOut = runCtx.Err() != nil
	return res, nil
}

func (b *box) PutFiles(_ context.Context, files []sandbox.File) error {
	if err := b.live(); err != nil {
		return err
	}
	for _, f := range files {
		p := b.host(f.Path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fmt.Errorf("put %s: %w", f.Path, err)
		}
		mode := f.Mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		if err := os.WriteFile(p, f.Data, mode); err != nil {
			return fmt.Errorf("put %s: %w", f.Path, err)
		}
		if err := os.Chmod(p, mode); err != nil {
			return fmt.Errorf("put %s: %w", f.Path, err)
		}
	}
	return nil
}

func (b *box) GetFiles(_ context.Context, paths []string) ([]sandbox.File, error) {
	if err := b.live(); err != nil {
		return nil, err
	}
	out := make([]sandbox.File, 0, len(paths))
	for _, p := range paths {
		h := b.host(p)
		data, err := os.ReadFile(h)
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", p, err)
		}
		st, err := os.Stat(h)
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", p, err)
		}
		out = append(out, sandbox.File{Path: p, Mode: st.Mode() & fs.ModePerm, Data: data})
	}
	return out, nil
}

func (b *box) Snapshot(context.Context) (sandbox.SnapshotRef, error) {
	return sandbox.SnapshotRef{}, sandbox.ErrNotSupported
}
func (b *box) Pause(context.Context) error  { return sandbox.ErrNotSupported }
func (b *box) Resume(context.Context) error { return sandbox.ErrNotSupported }

func (b *box) Destroy(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed {
		return nil
	}
	b.destroyed = true
	if err := os.RemoveAll(b.root); err != nil {
		return fmt.Errorf("remove sandbox root: %w", err)
	}
	return nil
}
