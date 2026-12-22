package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/secrets"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
	"github.com/duongbinh2k1/bloomery/pkg/pluginhost"
	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// Version is reported to the server at registration.
var Version = "dev" //nolint:gochecknoglobals // set by the binary

const (
	leaseWait         = 30 * time.Second
	heartbeatEvery    = 10 * time.Second
	retryMin          = 500 * time.Millisecond
	retryMax          = 15 * time.Second
	completeRetryTime = 10 * time.Minute
	envJoinToken      = "BLOOMERY_JOIN_TOKEN"
)

// Runner is the runner daemon (DESIGN §12).
type Runner struct {
	cfg       Config
	client    bloomeryv1connect.RunnerServiceClient
	signer    signer.Signer
	sandbox   sandbox.Provider
	harnesses map[string]harness.Harness
	// plugins owns the out-of-process plugins; Run stops them on return.
	plugins *pluginhost.Host
	log     *slog.Logger
	// heartbeat is the interval; tests shorten it.
	heartbeat time.Duration
	// mcp is the MCP gateway, started by the first task that needs it.
	mcpOnce sync.Once
	mcp     *mcpGateway
	mcpErr  error
	// scanner scans every change before it is pushed (ADR 0032).
	scanner secretScanner
	// baseScans remembers scans of checkouts agents start from (ADR 0054).
	baseScans baseScanCache
	// host reads the secrets the runner and its plugins use (ADR 0038).
	host plugin.Host
}

// mcpGateway returns the runner's MCP gateway, starting it once.
func (r *Runner) mcpGateway(ctx context.Context) (*mcpGateway, error) {
	r.mcpOnce.Do(func() { r.mcp, r.mcpErr = startMCPGateway(context.WithoutCancel(ctx), r.cfg.MCPGateway, r.log) })
	return r.mcp, r.mcpErr
}

// New loads the key (creating it on first start), builds plugins and
// registers with the server when there is no credential yet.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*Runner, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	for _, d := range []string{cfg.WorkDir, cfg.CacheDir, filepath.Dir(cfg.KeyFile), filepath.Dir(cfg.CredentialFile)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("runner: %w", err)
		}
	}
	res, err := secrets.New(ctx, cfg.Secrets, log)
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	host := res.Host()
	if p := cfg.ProviderKey; p.Env != "" {
		if err := host.Var(p.Env).Check(ctx); err != nil {
			return nil, fmt.Errorf("runner config: providerKey.env: %w", err)
		}
	}
	sg, err := signer.Builtins.New(ctx, "file", plugin.Config{"path": cfg.KeyFile, "create": true}, host)
	if err != nil {
		return nil, fmt.Errorf("runner key: %w", err)
	}
	plugins, err := pluginhost.New(cfg.Plugins, pluginhost.Options{CacheDir: filepath.Join(cfg.CacheDir, "plugins"), Secrets: res})
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	scanner, err := newBetterleaks()
	if err != nil {
		_ = plugins.Close()
		return nil, err
	}
	r := &Runner{cfg: cfg, signer: sg, plugins: plugins, log: log, heartbeat: heartbeatEvery, scanner: scanner, host: host}
	if err := r.openPlugins(ctx); err != nil {
		_ = plugins.Close()
		return nil, err
	}
	cred, err := r.credential(ctx)
	if err != nil {
		_ = plugins.Close()
		return nil, err
	}
	r.client = bloomeryv1connect.NewRunnerServiceClient(http.DefaultClient, cfg.Server,
		connect.WithInterceptors(bearer("Bearer "+cred)))
	log.InfoContext(ctx, "runner ready", "name", cfg.Name, "key_id", sg.KeyID(), "sandbox", cfg.Sandbox.Plugin,
		"isolation", string(r.sandbox.Info().Isolation), "harnesses", strings.Join(cfg.Harnesses, ","), "capacity", cfg.Capacity)
	return r, nil
}

// credential reads the stored credential or registers with a join token.
func (r *Runner) credential(ctx context.Context) (string, error) {
	raw, err := os.ReadFile(r.cfg.CredentialFile)
	if err == nil {
		return strings.TrimSpace(string(raw)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read credential: %w", err)
	}
	tok := r.cfg.JoinToken
	if tok == "" && r.cfg.JoinTokenFile != "" {
		b, err := os.ReadFile(r.cfg.JoinTokenFile)
		if err != nil {
			return "", fmt.Errorf("read join token: %w", err)
		}
		tok = strings.TrimSpace(string(b))
	}
	if tok == "" {
		tok = os.Getenv(envJoinToken)
	}
	if tok == "" {
		return "", fmt.Errorf("runner is not registered: set joinToken, joinTokenFile or %s (bloomery runner-token create)", envJoinToken)
	}
	der, err := x509.MarshalPKIXPublicKey(r.signer.PublicKey())
	if err != nil {
		return "", fmt.Errorf("encode public key: %w", err)
	}
	anon := bloomeryv1connect.NewRunnerServiceClient(http.DefaultClient, r.cfg.Server)
	resp, err := anon.Register(ctx, connect.NewRequest(&bloomeryv1.RegisterRequest{
		JoinToken: tok, Name: r.cfg.Name, PublicKey: der, Labels: r.cfg.Labels,
		Capabilities: &bloomeryv1.RunnerCapabilities{
			Harnesses: r.cfg.Harnesses, SandboxProvider: r.cfg.Sandbox.Plugin, Isolation: string(r.sandbox.Info().Isolation),
			Os: runtime.GOOS, Arch: runtime.GOARCH, Version: Version,
		},
	}))
	if err != nil {
		return "", fmt.Errorf("register runner: %w", err)
	}
	cred := resp.Msg.GetCredential()
	if err := writeSecret(r.cfg.CredentialFile, cred); err != nil {
		return "", err
	}
	r.log.InfoContext(ctx, "runner registered", "runner_id", resp.Msg.GetRunnerId(), "pool", resp.Msg.GetPool())
	return cred, nil
}

func writeSecret(path, value string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(value+"\n"), 0o600); err != nil {
		return fmt.Errorf("write credential: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write credential: %w", err)
	}
	return nil
}

// checkMounts refuses any mount that would expose the key or credential.
func (r *Runner) checkMounts(mounts []sandbox.Mount) error {
	dirs := make([]string, 0, len(mounts))
	for _, m := range mounts {
		dirs = append(dirs, m.Source)
	}
	for _, secret := range []string{r.cfg.KeyFile, r.cfg.CredentialFile} {
		if err := outside(secret, dirs); err != nil {
			return fmt.Errorf("refusing to create sandbox: %w", err)
		}
	}
	return nil
}

// Run leases and executes tasks until ctx ends, with up to Capacity tasks
// at once.
// openPlugins builds the sandbox provider and the harnesses.
func (r *Runner) openPlugins(ctx context.Context) error {
	sp, err := pluginhost.Open(ctx, r.plugins, sandbox.Builtins, r.cfg.Sandbox.Plugin, plugin.Config(r.cfg.Sandbox.Config))
	if err != nil {
		return fmt.Errorf("sandbox: %w", err)
	}
	r.sandbox = sp
	r.harnesses = make(map[string]harness.Harness, len(r.cfg.Harnesses))
	for _, name := range r.cfg.Harnesses {
		h, err := pluginhost.Open(ctx, r.plugins, harness.Builtins, r.cfg.harnessPlugin(name), plugin.Config(r.cfg.HarnessConfig[name]))
		if err != nil {
			return fmt.Errorf("harness %s: %w", name, err)
		}
		r.harnesses[name] = h
	}
	return nil
}

// Run leases and executes tasks until ctx ends, then stops the runner's
// plugin processes.
func (r *Runner) Run(ctx context.Context) error {
	defer func() {
		if err := r.plugins.Close(); err != nil {
			r.log.WarnContext(ctx, "stop plugins", "error", err)
		}
		if r.mcp != nil {
			r.mcp.close()
		}
	}()
	var wg sync.WaitGroup
	wg.Go(func() { r.pruneCacheLoop(ctx) })
	for i := range r.cfg.Capacity {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.slot(ctx, i)
		}()
	}
	wg.Wait()
	return nil
}

func (r *Runner) slot(ctx context.Context, n int) {
	backoff := retryMin
	for ctx.Err() == nil {
		resp, err := r.client.LeaseTask(ctx, connect.NewRequest(&bloomeryv1.LeaseTaskRequest{WaitSeconds: int32(leaseWait / time.Second)}))
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.log.WarnContext(ctx, "lease task", "slot", n, "error", err)
			sleep(ctx, backoff)
			backoff = min(backoff*2, retryMax)
			continue
		}
		backoff = retryMin
		if l := resp.Msg.GetLease(); l != nil {
			r.execute(ctx, l)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// execute runs one lease: heartbeats keep it alive, a lost lease cancels
// the work, and the result is sent until the server takes it.
func (r *Runner) execute(ctx context.Context, l *bloomeryv1.Lease) {
	log := r.log.With("task_id", l.GetTaskId())
	sum := sha256.Sum256(l.GetJobspec())
	if !bytes.Equal(sum[:], l.GetJobspecDigest()) {
		log.ErrorContext(ctx, "jobspec digest mismatch; dropping lease")
		return
	}
	var spec jobSpec
	if err := json.Unmarshal(l.GetJobspec(), &spec); err != nil || spec.TaskID != l.GetTaskId() {
		log.ErrorContext(ctx, "invalid jobspec; dropping lease", "error", err)
		return
	}
	log = log.With("run_id", spec.RunID, "node_key", spec.NodeKey)
	log.InfoContext(ctx, "task started", "kind", spec.Kind)

	tctx, endSpan := startSpan(telemetry.FromTraceparent(ctx, spec.Trace.Traceparent), "runner.task",
		attribute.String("bloomery.task_id", spec.TaskID), attribute.String("bloomery.kind", spec.Kind))
	taskCtx, cancel := context.WithCancelCause(tctx)
	defer cancel(nil)
	hbDone := make(chan struct{})
	go func() { defer close(hbDone); r.heartbeats(taskCtx, l, cancel, log) }()

	logCtx, stopLogs := context.WithCancel(context.WithoutCancel(ctx))
	x := &execution{r: r, lease: l, spec: spec, log: log, started: time.Now(),
		logs: newLogShipper(logCtx, r.client, l.GetTaskId(), l.GetLeaseId(), log, r.scanner)}
	out, err := x.run(taskCtx)
	cancel(nil)
	<-hbDone
	stopLogs()
	x.logs.wait()

	if cause := context.Cause(taskCtx); errors.Is(cause, errLeaseLost) {
		log.WarnContext(ctx, "lease lost; abandoning task")
		return
	}
	if ctx.Err() != nil {
		log.WarnContext(ctx, "runner stopping; the lease will expire and the task will be re-leased")
		return
	}
	endSpan(err)
	res := x.result(out, err)
	if err != nil {
		log.WarnContext(ctx, "task failed", "error", err)
	}
	att, aerr := x.attest(ctx, res)
	if aerr != nil {
		// Without an attestation the server refuses the result; the lease
		// expires and the task is retried.
		log.ErrorContext(ctx, "sign task attestation", "error", aerr)
		return
	}
	r.complete(ctx, l, res, att, log)
}

var errLeaseLost = errors.New("lease lost")

func (r *Runner) heartbeats(ctx context.Context, l *bloomeryv1.Lease, cancel context.CancelCauseFunc, log *slog.Logger) {
	t := time.NewTicker(r.heartbeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		_, err := r.client.Heartbeat(ctx, connect.NewRequest(&bloomeryv1.HeartbeatRequest{TaskId: l.GetTaskId(), LeaseId: l.GetLeaseId()}))
		switch {
		case err == nil:
		case connect.CodeOf(err) == connect.CodeFailedPrecondition:
			cancel(errLeaseLost)
			return
		case ctx.Err() == nil:
			log.WarnContext(ctx, "heartbeat", "error", err) // transient: the lease outlives a few misses
		}
	}
}

func (r *Runner) complete(ctx context.Context, l *bloomeryv1.Lease, res *bloomeryv1.TaskResult, att []byte, log *slog.Logger) {
	req := &bloomeryv1.CompleteTaskRequest{TaskId: l.GetTaskId(), LeaseId: l.GetLeaseId(),
		IdempotencyKey: "complete/" + l.GetLeaseId(), JobspecDigest: l.GetJobspecDigest(), Result: res, Attestation: att}
	deadline := time.Now().Add(completeRetryTime)
	backoff := retryMin
	for {
		resp, err := r.client.CompleteTask(ctx, connect.NewRequest(req))
		if err == nil {
			log.InfoContext(ctx, "task completed", "status", resp.Msg.GetStatus(), "commit", res.GetCommitSha())
			return
		}
		code := connect.CodeOf(err)
		if code == connect.CodeFailedPrecondition || code == connect.CodeInvalidArgument || code == connect.CodeNotFound ||
			ctx.Err() != nil || time.Now().After(deadline) {
			log.ErrorContext(ctx, "complete task", "error", err)
			return
		}
		log.WarnContext(ctx, "complete task; retrying", "error", err)
		sleep(ctx, backoff)
		backoff = min(backoff*2, retryMax)
	}
}

// transient reports whether a server call may succeed if repeated: the
// server is down, restarting or overloaded (DESIGN §29 chaos test).
func transient(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeUnknown, connect.CodeDeadlineExceeded, connect.CodeAborted, connect.CodeResourceExhausted:
		return true
	case connect.CodeCanceled:
		// connect reports a connection the server reset (a restart) as
		// canceled; our own cancellation is checked through ctx instead.
		return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
	}
	return false
}

// retryTransient calls fn until it succeeds, fails for a reason repeating
// cannot fix, ctx ends or completeRetryTime passes. fn must be idempotent.
func retryTransient(ctx context.Context, log *slog.Logger, what string, fn func() error) error {
	deadline := time.Now().Add(completeRetryTime)
	backoff := retryMin
	for {
		err := fn()
		if err == nil || !transient(err) || ctx.Err() != nil || time.Now().After(deadline) {
			return err
		}
		log.WarnContext(ctx, what+"; retrying", "error", err)
		sleep(ctx, backoff)
		backoff = min(backoff*2, retryMax)
	}
}

// bearer sets the Authorization header on every call.
type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		req.Header().Set("Authorization", string(b))
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		conn.RequestHeader().Set("Authorization", string(b))
		return conn
	}
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}
