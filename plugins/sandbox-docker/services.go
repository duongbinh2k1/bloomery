package sandboxdocker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

var _ sandbox.Attacher = (*box)(nil)

// serviceReadyTimeout bounds how long a service may take to listen (a
// database loading fixtures).
const serviceReadyTimeout = 3 * time.Minute

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// Attach implements sandbox.Attacher: the service runs on the sandbox's
// internal network only, under its name as a network alias. It is not
// read-only and keeps the image's default capabilities (database images
// switch users at start), but runs with no-new-privileges and limits, and
// has no route out.
func (b *box) Attach(ctx context.Context, svc sandbox.Service) error {
	if err := b.alive(); err != nil {
		return err
	}
	if !serviceName.MatchString(svc.Name) || svc.Name == ProxyAlias {
		return fmt.Errorf("docker sandbox: invalid service name %q", svc.Name)
	}
	if svc.Image == "" || svc.Port < 1 || svc.Port > 65535 {
		return fmt.Errorf("docker sandbox: service %s needs an image and a port", svc.Name)
	}
	container := "bloomery-svc-" + b.id + "-" + svc.Name
	b.mu.Lock()
	if b.services == nil {
		b.services = map[string]string{}
	}
	if _, dup := b.services[svc.Name]; dup {
		b.mu.Unlock()
		return fmt.Errorf("docker sandbox: service %s is already attached", svc.Name)
	}
	b.services[svc.Name] = container
	b.mu.Unlock()

	dir, err := os.MkdirTemp("", "bloomery-svc-*")
	if err != nil {
		return fmt.Errorf("docker sandbox: %w", err)
	}
	b.onDestroy(func(context.Context) { _ = os.RemoveAll(dir) })
	args := []string{"run", "-d", "--name", container, "--label", LabelSandbox + "=" + b.id,
		"--network", b.network, "--network-alias", svc.Name,
		"--security-opt", "no-new-privileges", "--pids-limit", "512", "--memory", "1g"}
	for i, f := range svc.Files {
		if !path.IsAbs(f.Path) || strings.ContainsAny(f.Path, ",\n") {
			return fmt.Errorf("docker sandbox: service %s: file path %q must be absolute", svc.Name, f.Path)
		}
		host := filepath.Join(dir, strconv.Itoa(i))
		if err := os.WriteFile(host, f.Data, 0o644); err != nil { //nolint:gosec // read by the service's own user
			return fmt.Errorf("docker sandbox: %w", err)
		}
		args = append(args, "--mount", "type=bind,src="+host+",dst="+path.Clean(f.Path)+",readonly")
	}
	ef, cleanup, err := envFile(svc.Env)
	if err != nil {
		return err
	}
	args = append(append([]string{args[0]}, ef...), args[1:]...)
	_, err = b.cli(ctx, nil, append(args, svc.Image)...)
	cleanup()
	if err != nil {
		return fmt.Errorf("docker sandbox: service %s: %w", svc.Name, err)
	}
	return b.serviceReady(ctx, container, svc.Port)
}

// serviceReady waits until the service listens on port, read from
// /proc/net/tcp{,6} inside it (no client tools needed in the image). A
// database image that loads fixtures opens its TCP port only after loading.
func (b *box) serviceReady(ctx context.Context, container string, port int) error {
	probe := fmt.Sprintf(`cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | grep -q -E ':%04X [0-9A-F]+:0000 0A'`, port)
	deadline := time.Now().Add(serviceReadyTimeout)
	for {
		if _, err := b.cli(ctx, nil, "exec", container, "sh", "-c", probe); err == nil {
			return nil
		}
		state, _ := b.cli(ctx, nil, "inspect", "-f", "{{.State.Running}}", container)
		if strings.TrimSpace(state) == "false" || time.Now().After(deadline) || ctx.Err() != nil {
			logs, _ := b.cli(context.WithoutCancel(ctx), nil, "logs", "--tail", "30", container)
			why := "did not listen in time"
			if strings.TrimSpace(state) == "false" {
				why = "exited"
			}
			return fmt.Errorf("docker sandbox: service %s %s on port %d; logs:\n%s", container, why, port, strings.TrimSpace(logs))
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// Detach implements sandbox.Attacher.
func (b *box) Detach(ctx context.Context, name string) error {
	b.mu.Lock()
	container, ok := b.services[name]
	delete(b.services, name)
	b.mu.Unlock()
	if !ok {
		return errors.New("docker sandbox: no such service " + name)
	}
	if _, err := b.cli(context.WithoutCancel(ctx), nil, "rm", "-f", "-v", container); err != nil {
		return fmt.Errorf("docker sandbox: detach %s: %w", name, err)
	}
	return nil
}
