package sandboxdocker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

var _ sandbox.StdioAttacher = (*box)(nil)

// AttachStdio implements sandbox.StdioAttacher (ADR 0076): the helper runs
// from a digest-pinned image with a read-only root, no capabilities,
// no-new-privileges, limits, a tmpfs /tmp and no mounts. It is not on the
// sandbox's network: it has none, or with an egress allowlist its own
// internal network and egress proxy. Its environment goes through an env
// file that is removed once the container is created, before it starts.
func (b *box) AttachStdio(ctx context.Context, svc sandbox.StdioService) (io.ReadWriteCloser, error) {
	if err := b.alive(); err != nil {
		return nil, err
	}
	args, err := stdioCreateArgs(b.id, svc)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.helpers == nil {
		b.helpers = map[string]bool{}
	}
	if b.helpers[svc.Name] {
		b.mu.Unlock()
		return nil, fmt.Errorf("docker sandbox: helper %s is already attached", svc.Name)
	}
	b.helpers[svc.Name] = true
	b.mu.Unlock()

	container := stdioContainer(b.id, svc.Name)
	env := map[string]string{}
	for k, v := range svc.Env {
		env[k] = v
	}
	network := "none"
	if len(svc.Egress.Allow) > 0 {
		if b.p == nil || b.p.net == nil {
			return nil, fmt.Errorf("docker sandbox: helper %s allows egress but no egress proxy is configured", svc.Name)
		}
		network = container
		if _, err := b.cli(ctx, nil, "network", "create", "--internal", "--label", LabelSandbox+"="+b.id, network); err != nil {
			return nil, fmt.Errorf("docker sandbox: helper %s network: %w", svc.Name, err)
		}
		b.onDestroy(func(ctx context.Context) { _, _ = b.cli(ctx, nil, "network", "rm", "-f", network) })
		penv, release, err := b.p.net.Start(ctx, b.bin, b.id+"-"+svc.Name, network, svc.Egress.Allow)
		if err != nil {
			return nil, fmt.Errorf("docker sandbox: helper %s egress: %w", svc.Name, err)
		}
		b.onDestroy(func(context.Context) { release() })
		for k, v := range penv {
			env[k] = v
		}
	}
	ef, cleanup, err := envFile(env)
	if err != nil {
		return nil, err
	}
	args = append(append([]string{"create"}, ef...), append([]string{"--network", network}, args...)...)
	b.onDestroy(func(ctx context.Context) { _, _ = b.cli(ctx, nil, "rm", "-f", container) })
	_, err = b.cli(ctx, nil, args...)
	cleanup() // the values are in the container now
	if err != nil {
		return nil, fmt.Errorf("docker sandbox: helper %s: %w", svc.Name, err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), b.bin, "start", "--attach", "--interactive", container) //nolint:gosec // fixed binary and arguments
	cmd.Env = cliEnv()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("docker sandbox: helper %s: %w", svc.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("docker sandbox: helper %s: %w", svc.Name, err)
	}
	cmd.Stderr = io.Discard // a server's own logs; never forwarded (may echo its env)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("docker sandbox: helper %s: %w", svc.Name, err)
	}
	h := &helper{stdin: stdin, stdout: stdout, stop: func() {
		_, _ = b.cli(context.Background(), nil, "rm", "-f", container)
		_ = cmd.Wait()
	}}
	b.onDestroy(func(context.Context) { _ = h.Close() })
	return h, nil
}

func stdioContainer(id, name string) string { return "bloomery-mcp-" + id + "-" + name }

// stdioCreateArgs are the `docker create` arguments after the env file
// and network: hardening, the image and its arguments.
func stdioCreateArgs(id string, svc sandbox.StdioService) ([]string, error) {
	if !serviceName.MatchString(svc.Name) || svc.Name == ProxyAlias {
		return nil, fmt.Errorf("docker sandbox: invalid helper name %q", svc.Name)
	}
	if !strings.Contains(svc.Image, "@sha256:") || strings.HasPrefix(svc.Image, "-") {
		return nil, fmt.Errorf("docker sandbox: helper %s: image %q must be pinned by digest", svc.Name, svc.Image)
	}
	args := []string{"--interactive", "--name", stdioContainer(id, svc.Name), "--label", LabelSandbox + "=" + id,
		"--init", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", "256", "--memory", "512m", "--ulimit", "nofile=4096:4096",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=64m,mode=1777", svc.Image}
	return append(args, svc.Command...), nil
}

// helper is a running stdio helper.
type helper struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	once   sync.Once
	stop   func()
}

// Read reads the helper's stdout. Once the helper is stopped (Close or the
// sandbox's Destroy), exec closes the pipe; that is the end of its output,
// so it reads as io.EOF rather than "file already closed".
func (h *helper) Read(p []byte) (int, error) {
	n, err := h.stdout.Read(p)
	if errors.Is(err, os.ErrClosed) {
		err = io.EOF
	}
	return n, err
}

func (h *helper) Write(p []byte) (int, error) { return h.stdin.Write(p) }

// Close stops and removes the helper; it is safe to call more than once.
func (h *helper) Close() error {
	var err error
	h.once.Do(func() {
		err = h.stdin.Close()
		h.stop()
	})
	return err
}
