// Package sandboxdocker is the builtin `docker` sandbox provider (DESIGN
// §13.2): one long-lived container per sandbox, driven through the docker
// CLI (or podman, which takes the same flags). It may only import pkg/.
//
// Every container runs with a read-only root filesystem, a non-root user,
// all capabilities dropped, no-new-privileges, the runtime's default seccomp
// profile, an init process, pid/memory/cpu limits and no network unless the
// caller provides one (the egress proxy's internal network, DESIGN §13.3).
package sandboxdocker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the provider's registry name.
const Name = "docker"

const (
	// DefaultImage runs when the spec names no image.
	DefaultImage = "docker.io/library/alpine:3.20"
	// Home is HOME inside the container (a tmpfs).
	Home = "/home/sandbox"
	// LabelSandbox marks Bloomery's containers with the sandbox id.
	LabelSandbox = "dev.bloomery.sandbox"

	defaultPidsLimit = 512
	defaultTmpfsMB   = 512
	missingExit      = 44 // GetFiles: the file does not exist
	pidDir           = "/tmp/.bloomery"
	readyTimeout     = 30 * time.Second
)

// Config is the plugin configuration (runner.yaml sandboxConfig).
type Config struct {
	// Binary is the CLI to call; default: docker, else podman, from PATH.
	Binary string `json:"binary,omitempty"`
	// DefaultImage is used when the spec names no image.
	DefaultImage string `json:"defaultImage,omitempty"`
	// User is uid:gid inside the container; default: the runner's own ids
	// (so workspace files stay writable), or 65532:65532 for a root runner.
	User string `json:"user,omitempty"`
	// Runtime selects an OCI runtime (for example runsc); empty: default.
	Runtime string `json:"runtime,omitempty"`
	// SeccompProfile is a seccomp profile path; empty: the runtime default.
	SeccompProfile string `json:"seccompProfile,omitempty"`
	PidsLimit      int    `json:"pidsLimit,omitempty"`
	TmpfsMB        int    `json:"tmpfsMB,omitempty"`
	// EgressProxyBinary is a linux build of bloomery, run as the egress
	// proxy sidecar (ADR 0016); default: the runner's own executable on
	// linux. Without it, specs with an egress allowlist are refused.
	EgressProxyBinary string `json:"egressProxyBinary,omitempty"`
	// EgressImage runs the proxy binary; default DefaultImage (needs wget
	// for the readiness check).
	EgressImage string `json:"egressImage,omitempty"`
	// EgressNetwork is the shared outbound network the proxy uses; created
	// when missing. Default "bloomery-egress".
	EgressNetwork string `json:"egressNetwork,omitempty"`
}

func init() {
	sandbox.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (sandbox.Provider, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c), nil
	})
}

// networker puts an egress proxy on a sandbox's internal network (DESIGN
// §13.3). Without one, only specs with an empty allowlist can be created.
type networker interface {
	// Start runs the proxy for this allowlist on network and returns the
	// environment that points the sandbox's tools at it, and a release
	// function called on Destroy.
	Start(ctx context.Context, bin, sandboxID, network string, allow []string) (env map[string]string, release func(), err error)
}

// Provider is the docker sandbox provider.
type Provider struct {
	cfg Config
	net networker
}

// New returns the provider.
func New(cfg Config) *Provider {
	if cfg.DefaultImage == "" {
		cfg.DefaultImage = DefaultImage
	}
	if cfg.User == "" {
		cfg.User = defaultUser()
	}
	if cfg.PidsLimit == 0 {
		cfg.PidsLimit = defaultPidsLimit
	}
	if cfg.TmpfsMB == 0 {
		cfg.TmpfsMB = defaultTmpfsMB
	}
	if cfg.EgressImage == "" {
		cfg.EgressImage = cfg.DefaultImage
	}
	if cfg.EgressNetwork == "" {
		cfg.EgressNetwork = defaultEgressNetwork
	}
	if cfg.EgressProxyBinary == "" && runtime.GOOS == "linux" {
		if exe, err := os.Executable(); err == nil {
			cfg.EgressProxyBinary = exe
		}
	}
	// The binary is bind-mounted into the proxy container, and docker and
	// podman only mount absolute paths: a relative one names a file
	// relative to the runner's working directory.
	if cfg.EgressProxyBinary != "" && !filepath.IsAbs(cfg.EgressProxyBinary) {
		if abs, err := filepath.Abs(cfg.EgressProxyBinary); err == nil {
			cfg.EgressProxyBinary = abs
		}
	}
	p := &Provider{cfg: cfg}
	if cfg.EgressProxyBinary != "" {
		p.net = &proxyNet{cfg: cfg}
	}
	return p
}

// Binary returns the CLI the provider calls.
func (p *Provider) Binary() (string, error) { return findBinary(p.cfg.Binary) }

func defaultUser() string {
	uid, gid := os.Getuid(), os.Getgid()
	if uid <= 0 {
		return "65532:65532"
	}
	return fmt.Sprintf("%d:%d", uid, gid)
}

func findBinary(want string) (string, error) {
	if want != "" {
		return exec.LookPath(want)
	}
	for _, b := range []string{"docker", "podman"} {
		if p, err := exec.LookPath(b); err == nil {
			return p, nil
		}
	}
	return "", errors.New("docker sandbox: neither docker nor podman is on PATH")
}

// Info implements sandbox.Provider.
func (p *Provider) Info() sandbox.ProviderInfo {
	return sandbox.ProviderInfo{Name: Name, Isolation: sandbox.IsolationContainer, Features: sandbox.Features{EgressControl: true}}
}

// Create implements sandbox.Provider.
func (p *Provider) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	bin, err := findBinary(p.cfg.Binary)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	b := &box{bin: bin, id: id, name: "bloomery-" + id, workdir: spec.Workdir, env: map[string]string{}, p: p}
	if b.workdir == "" {
		b.workdir = "/"
	}
	for k, v := range spec.Env {
		b.env[k] = v
	}
	if len(spec.Egress.Allow) > 0 && p.net == nil {
		return nil, errors.New("docker sandbox: the spec allows egress but no egress proxy is configured")
	}
	// Every sandbox gets its own internal network: no route out, reachable
	// only by the egress sidecar and attached services.
	b.network = "bloomery-sb-" + id
	if _, err := b.cli(ctx, nil, "network", "create", "--internal", "--label", LabelSandbox+"="+id, b.network); err != nil {
		return nil, fmt.Errorf("docker sandbox: network: %w", err)
	}
	b.onDestroy(func(ctx context.Context) { _, _ = b.cli(ctx, nil, "network", "rm", "-f", b.network) })
	fail := func(err error) (sandbox.Sandbox, error) {
		_ = b.Destroy(context.WithoutCancel(ctx))
		return nil, err
	}
	if len(spec.Egress.Allow) > 0 {
		env, release, err := p.net.Start(ctx, bin, id, b.network, spec.Egress.Allow)
		if err != nil {
			return fail(fmt.Errorf("docker sandbox: egress: %w", err))
		}
		b.onDestroy(func(context.Context) { release() })
		for k, v := range env {
			b.env[k] = v
		}
	}
	args, err := p.runArgs(b, spec, b.network)
	if err != nil {
		return fail(err)
	}
	ef, cleanup, err := envFile(b.env)
	if err != nil {
		return fail(err)
	}
	// The env file goes right after `run`, before the image.
	args = append(append([]string{args[0]}, ef...), args[1:]...)
	_, err = b.cli(ctx, nil, args...)
	cleanup()
	if err != nil {
		return fail(fmt.Errorf("docker sandbox: create: %w", err))
	}
	if err := b.ready(ctx); err != nil {
		_ = b.Destroy(context.WithoutCancel(ctx))
		return nil, err
	}
	if spec.Timeout > 0 {
		// Under the lock: a short timeout can fire Destroy, which reads
		// b.timer, before AfterFunc has returned.
		b.mu.Lock()
		b.timer = time.AfterFunc(spec.Timeout, func() { _ = b.Destroy(context.Background()) })
		b.mu.Unlock()
	}
	return b, nil
}

// ready waits until the container accepts exec: `run -d` can return before
// the container is running.
func (b *box) ready(ctx context.Context) error {
	deadline := time.Now().Add(readyTimeout)
	for {
		_, err := b.cli(ctx, nil, "exec", b.name, "true")
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("docker sandbox: container did not start: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// runArgs builds `docker run`. Environment values go through an env file
// (envFile), so they never appear in the process list.
func (p *Provider) runArgs(b *box, spec sandbox.Spec, network string) ([]string, error) {
	image := spec.Template.Image
	if spec.Template.Digest != "" && !strings.Contains(image, "@") {
		image = strings.SplitN(image, ":", 2)[0] + "@" + spec.Template.Digest
	}
	if image == "" {
		image = p.cfg.DefaultImage
	}
	tmpfs := fmt.Sprintf("rw,nosuid,nodev,size=%dm,mode=1777", p.cfg.TmpfsMB)
	args := []string{"run", "-d", "--name", b.name, "--label", LabelSandbox + "=" + b.id,
		"--init", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", p.cfg.User, "--network", network,
		"--pids-limit", strconv.Itoa(p.cfg.PidsLimit), "--ulimit", "nofile=4096:4096",
		"--tmpfs", "/tmp:" + tmpfs, "--tmpfs", Home + ":" + tmpfs,
		"-w", b.workdir, "-e", "HOME=" + Home}
	if p.cfg.SeccompProfile != "" {
		args = append(args, "--security-opt", "seccomp="+p.cfg.SeccompProfile)
	}
	if p.cfg.Runtime != "" {
		args = append(args, "--runtime", p.cfg.Runtime)
	}
	if spec.MemoryMB > 0 {
		args = append(args, "--memory", fmt.Sprintf("%dm", spec.MemoryMB), "--memory-swap", fmt.Sprintf("%dm", spec.MemoryMB))
	}
	if spec.CPU > 0 {
		args = append(args, "--cpus", strconv.Itoa(spec.CPU))
	}
	for _, m := range spec.Mounts {
		if strings.ContainsAny(m.Source+m.Target, ",\n") || !path.IsAbs(m.Target) {
			return nil, fmt.Errorf("docker sandbox: unsupported mount %q -> %q", m.Source, m.Target)
		}
		opt := "type=bind,src=" + m.Source + ",dst=" + m.Target
		if m.ReadOnly {
			opt += ",readonly"
		}
		args = append(args, "--mount", opt)
	}
	// Clear the image's entrypoint: the container only idles; commands come
	// through exec.
	return append(args, "--entrypoint", "", image, "tail", "-f", "/dev/null"), nil
}

// envFile writes env as a docker --env-file (one KEY=VALUE per line, 0600)
// and returns the flag to add, or nothing for an empty env. The caller
// removes the file once the CLI has read it.
func envFile(env map[string]string) ([]string, func(), error) {
	if len(env) == 0 {
		return nil, func() {}, nil
	}
	var buf bytes.Buffer
	for _, k := range sortedKeys(env) {
		v := env[k]
		if k == "" || strings.ContainsAny(k, "=\n") || strings.ContainsAny(v, "\n\r\x00") {
			return nil, nil, fmt.Errorf("docker sandbox: environment variable %q cannot be passed (name or multi-line value)", k)
		}
		buf.WriteString(k + "=" + v + "\n")
	}
	f, err := os.CreateTemp("", "bloomery-env-*")
	if err != nil {
		return nil, nil, fmt.Errorf("docker sandbox: %w", err)
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		cleanup()
		return nil, nil, fmt.Errorf("docker sandbox: %w", err)
	}
	if err := f.Close(); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("docker sandbox: %w", err)
	}
	return []string{"--env-file", f.Name()}, cleanup, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func newID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("docker sandbox: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// box is one container.
type box struct {
	bin, id, name, workdir string
	network                string
	env                    map[string]string
	timer                  *time.Timer
	seq                    atomic.Int64

	mu        sync.Mutex
	destroyed bool
	cleanups  []func(context.Context) // run in reverse after the container is removed
	services  map[string]string       // service name -> container
	helpers   map[string]bool         // stdio helper names (ADR 0076)
	// p is the provider, for the egress proxy of stdio helpers.
	p *Provider
}

func (b *box) onDestroy(f func(context.Context)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cleanups = append(b.cleanups, f)
}

func (b *box) ID() string { return b.id }

func (b *box) alive() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.destroyed {
		return errors.New("docker sandbox: destroyed")
	}
	return nil
}

// cli runs the docker CLI with the host environment it needs.
func (b *box) cli(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	return runCLI(ctx, b.bin, stdin, args...)
}

func runCLI(ctx context.Context, bin string, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = cliEnv()
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w: %s", path.Base(bin), args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// cliEnv is what the docker CLI itself needs from the host to find the
// daemon or podman machine. Nothing of it reaches the container.
func cliEnv() []string {
	var out []string
	for _, k := range []string{"PATH", "HOME", "USER", "TMPDIR", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
		"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "CONTAINER_HOST", "CONTAINER_CONNECTION"} {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func (b *box) dir(d string) string {
	switch {
	case d == "":
		return b.workdir
	case path.IsAbs(d):
		return path.Clean(d)
	default:
		return path.Join(b.workdir, d)
	}
}

// Exec implements sandbox.Sandbox. The command runs under a shell that
// records its pid: `docker exec` makes it a process-group leader, so a
// timeout or cancel kills the whole group inside the container (killing the
// CLI alone would leave it running).
func (b *box) Exec(ctx context.Context, req sandbox.ExecRequest) (sandbox.ExecResult, error) {
	if err := b.alive(); err != nil {
		return sandbox.ExecResult{}, err
	}
	if len(req.Cmd) == 0 {
		return sandbox.ExecResult{}, errors.New("docker sandbox: empty command")
	}
	pidFile := fmt.Sprintf("%s/%d.pid", pidDir, b.seq.Add(1))
	ef, cleanup, err := envFile(req.Env)
	if err != nil {
		return sandbox.ExecResult{}, err
	}
	defer cleanup()
	args := append([]string{"exec"}, ef...)
	if req.Stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, "-w", b.dir(req.Dir))
	wrapper := `mkdir -p ` + pidDir + ` && echo $$ > "$0" && exec "$@"`
	args = append(append(args, b.name, "sh", "-c", wrapper, pidFile), req.Cmd...)

	// Not bound to ctx: on cancel the process group inside the container is
	// killed first (see below); killing only the CLI would leave it running.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), b.bin, args...) //nolint:gosec // the docker CLI with our own arguments
	cmd.Env = cliEnv()
	cmd.Stdin = req.Stdin
	cmd.Stdout, cmd.Stderr = orDiscard(req.Stdout), orDiscard(req.Stderr)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return sandbox.ExecResult{}, fmt.Errorf("docker sandbox: exec: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var timeout <-chan time.Time
	if req.Timeout > 0 {
		t := time.NewTimer(req.Timeout)
		defer t.Stop()
		timeout = t.C
	}
	timedOut := false
	select {
	case err = <-done:
	case <-timeout:
		timedOut = true
		b.kill(pidFile)
		err = waitOrKill(cmd, done)
	case <-ctx.Done():
		b.kill(pidFile)
		_ = waitOrKill(cmd, done)
		return sandbox.ExecResult{Duration: time.Since(start)}, fmt.Errorf("docker sandbox: %w", ctx.Err())
	}
	res := sandbox.ExecResult{Duration: time.Since(start), TimedOut: timedOut}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
		if res.ExitCode < 0 {
			res.ExitCode = 137
		}
	default:
		return res, fmt.Errorf("docker sandbox: exec: %w", err)
	}
	if aerr := b.alive(); aerr != nil {
		return res, aerr
	}
	return res, nil
}

// kill sends SIGKILL to the command's process group inside the container.
func (b *box) kill(pidFile string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = b.cli(ctx, nil, "exec", b.name, "sh", "-c", `kill -KILL -"$(cat "$0")" 2>/dev/null || kill -KILL "$(cat "$0")"`, pidFile)
}

// waitOrKill waits for the CLI after the in-container kill, killing the CLI
// itself if it lingers.
func waitOrKill(cmd *exec.Cmd, done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		return <-done
	}
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

func (b *box) abs(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("docker sandbox: invalid path %q", p)
	}
	return b.dir(p), nil
}

// PutFiles implements sandbox.Sandbox. Files are written from inside the
// container, so a path can never reach the host outside its mounts.
func (b *box) PutFiles(ctx context.Context, files []sandbox.File) error {
	if err := b.alive(); err != nil {
		return err
	}
	for _, f := range files {
		p, err := b.abs(f.Path)
		if err != nil {
			return err
		}
		mode := f.Mode.Perm()
		if mode == 0 {
			mode = 0o644
		}
		script := `mkdir -p "$(dirname "$0")" && cat > "$0" && chmod "$1" "$0"`
		if _, err := b.cli(ctx, bytes.NewReader(f.Data), "exec", "-i", b.name, "sh", "-c", script, p, strconv.FormatUint(uint64(mode), 8)); err != nil {
			return fmt.Errorf("docker sandbox: put %s: %w", f.Path, err)
		}
	}
	return nil
}

// GetFiles implements sandbox.Sandbox.
func (b *box) GetFiles(ctx context.Context, paths []string) ([]sandbox.File, error) {
	if err := b.alive(); err != nil {
		return nil, err
	}
	out := make([]sandbox.File, 0, len(paths))
	for _, rel := range paths {
		p, err := b.abs(rel)
		if err != nil {
			return nil, err
		}
		var data, meta bytes.Buffer
		cmd := exec.CommandContext(ctx, b.bin, "exec", b.name, "sh", "-c", //nolint:gosec // the docker CLI with our own arguments
			`test -f "$0" || exit `+strconv.Itoa(missingExit)+`; stat -c %a "$0" >&2 && cat "$0"`, p)
		cmd.Env = cliEnv()
		cmd.Stdout, cmd.Stderr = &data, &meta
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == missingExit {
				return nil, fmt.Errorf("docker sandbox: %s: %w", rel, fs.ErrNotExist)
			}
			return nil, fmt.Errorf("docker sandbox: get %s: %w: %s", rel, err, strings.TrimSpace(meta.String()))
		}
		mode, err := strconv.ParseUint(strings.TrimSpace(meta.String()), 8, 32)
		if err != nil {
			mode = 0o644
		}
		out = append(out, sandbox.File{Path: rel, Mode: fs.FileMode(mode), Data: data.Bytes()})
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

// Destroy implements sandbox.Sandbox.
func (b *box) Destroy(ctx context.Context) error {
	b.mu.Lock()
	if b.destroyed {
		b.mu.Unlock()
		return nil
	}
	b.destroyed = true
	timer := b.timer
	cleanups := b.cleanups
	services := make([]string, 0, len(b.services))
	for _, c := range b.services {
		services = append(services, c)
	}
	b.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	bg := context.WithoutCancel(ctx)
	_, err := b.cli(bg, nil, append([]string{"rm", "-f", "-v", b.name}, services...)...)
	for i := len(cleanups) - 1; i >= 0; i-- {
		cleanups[i](bg)
	}
	if err != nil {
		return fmt.Errorf("docker sandbox: destroy: %w", err)
	}
	return nil
}
