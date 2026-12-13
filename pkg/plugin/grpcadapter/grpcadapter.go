// Package grpcadapter runs plugins out of process (DESIGN §23.2): it
// converts the Go interfaces in pkg/plugin to and from the gRPC protocol in
// proto/bloomery/plugin/v1alpha1, carried by hashicorp/go-plugin.
//
// A plugin binary calls Serve with its factory:
//
//	func main() { grpcadapter.Serve(func(cfg plugin.Config) (sandbox.Provider, error) { … }) }
//
// The host starts it with Launch and gets the interface back:
//
//	p, closer, err := grpcadapter.Launch[sandbox.Provider](ctx, "/path/to/plugin", cfg)
//
// Supported interfaces: sandbox.Provider, harness.Harness, scm.Provider,
// signer.Signer and gateway.Gateway.
package grpcadapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/duongbinh2k1/bloomery/gen/go/bloomery/plugin/v1alpha1"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

// Handshake is shared by the host and every plugin binary. A binary built
// against another protocol version refuses to start.
var Handshake = goplugin.HandshakeConfig{
	ProtocolVersion:  1,
	MagicCookieKey:   "BLOOMERY_PLUGIN",
	MagicCookieValue: plugin.APIVersion,
}

// Kind names of the interfaces, as used in the go-plugin plugin map.
const (
	KindSandbox = "sandbox"
	KindHarness = "harness"
	KindSCM     = "scm"
	KindSigner  = "signer"
	KindGateway = "gateway"
)

// KindOf returns the kind name for T, or "" when T is not supported.
func KindOf[T any]() string { return kindOf[T]() }

// kindOf returns the kind for T, or "" when T is not supported.
func kindOf[T any]() string {
	switch any((*T)(nil)).(type) {
	case *sandbox.Provider:
		return KindSandbox
	case *harness.Harness:
		return KindHarness
	case *scm.Provider:
		return KindSCM
	case *signer.Signer:
		return KindSigner
	case *gateway.Gateway:
		return KindGateway
	}
	return ""
}

// pluginFor wraps a factory (nil on the host side) in the go-plugin
// plugin of its kind.
func pluginFor(kind string, factory any) goplugin.Plugin {
	switch kind {
	case KindSandbox:
		f, _ := factory.(plugin.Factory[sandbox.Provider])
		return &sandboxPlugin{factory: f}
	case KindHarness:
		f, _ := factory.(plugin.Factory[harness.Harness])
		return &harnessPlugin{factory: f}
	case KindSCM:
		f, _ := factory.(plugin.Factory[scm.Provider])
		return &scmPlugin{factory: f}
	case KindSigner:
		f, _ := factory.(plugin.Factory[signer.Signer])
		return &signerPlugin{factory: f}
	case KindGateway:
		f, _ := factory.(plugin.Factory[gateway.Gateway])
		return &gatewayPlugin{factory: f}
	}
	return nil
}

// PluginSet returns the go-plugin plugin map serving factory (for tests
// that connect host and plugin in one process, with
// goplugin.TestPluginGRPCConn).
func PluginSet[T any](factory plugin.Factory[T]) goplugin.PluginSet {
	kind := kindOf[T]()
	if kind == "" {
		panic(fmt.Sprintf("grpcadapter: unsupported plugin interface %T", (*T)(nil)))
	}
	return goplugin.PluginSet{kind: pluginFor(kind, factory)}
}

// Serve serves factory's interface to the host that started this process.
// It does not return.
func Serve[T any](factory plugin.Factory[T]) {
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins:         PluginSet(factory),
		GRPCServer:      goplugin.DefaultGRPCServer,
		Logger:          hclog.New(&hclog.LoggerOptions{Name: "bloomery-plugin", Output: os.Stderr, Level: hclog.Info}),
	})
}

// baseEnv is what every plugin process gets from the host environment.
var baseEnv = []string{"PATH", "HOME", "TMPDIR", "LANG", "TZ"}

// Option changes how Launch starts a plugin.
type Option func(*launchOptions)

type launchOptions struct {
	env  []string
	host plugin.Host
}

// WithEnv passes the named host environment variables to the plugin, for
// example the variable a `tokenEnv` setting names. Nothing else from the
// host environment reaches it.
func WithEnv(names ...string) Option {
	return func(o *launchOptions) { o.env = append(o.env, names...) }
}

// WithHost resolves the names given to WithEnv through host's secrets
// (ADR 0038) instead of the host environment. The plugin sees the values
// of the moment it starts.
func WithHost(host plugin.Host) Option {
	return func(o *launchOptions) { o.host = host }
}

// Launch starts the plugin binary at path, hands it cfg and returns its
// interface. Close the closer to stop the process. A crash of the plugin
// fails the calls in flight; it never takes the host down. The plugin
// sees only a minimal environment plus what WithEnv names, and talks to
// the host over mTLS.
func Launch[T any](ctx context.Context, path string, cfg plugin.Config, opts ...Option) (T, io.Closer, error) {
	var zero T
	kind := kindOf[T]()
	if kind == "" {
		return zero, nil, fmt.Errorf("grpcadapter: unsupported plugin interface %T", (*T)(nil))
	}
	var o launchOptions
	for _, opt := range opts {
		opt(&o)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), path) //nolint:gosec // the operator names the plugin binary
	for _, name := range baseEnv {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	for _, name := range o.env {
		v, err := o.host.Secret(ctx, name)
		if errors.Is(err, plugin.ErrSecretNotSet) {
			continue // the plugin reports what it misses
		}
		if err != nil {
			return zero, nil, fmt.Errorf("start %s plugin %s: %w", kind, path, err)
		}
		cmd.Env = append(cmd.Env, name+"="+v)
	}
	client := goplugin.NewClient(&goplugin.ClientConfig{
		HandshakeConfig:  Handshake,
		Plugins:          goplugin.PluginSet{kind: pluginFor(kind, nil)},
		Cmd:              cmd,
		SkipHostEnv:      true,
		AllowedProtocols: []goplugin.Protocol{goplugin.ProtocolGRPC},
		AutoMTLS:         true,
		Logger:           hclog.New(&hclog.LoggerOptions{Name: "plugin." + kind, Output: os.Stderr, Level: hclog.Info}),
	})
	rpc, err := client.Client()
	if err != nil {
		client.Kill()
		return zero, nil, fmt.Errorf("start %s plugin %s: %w", kind, path, err)
	}
	raw, err := rpc.Dispense(kind)
	if err != nil {
		client.Kill()
		return zero, nil, fmt.Errorf("dispense %s plugin %s: %w", kind, path, err)
	}
	p, err := Init[T](ctx, raw, cfg)
	if err != nil {
		client.Kill()
		return zero, nil, fmt.Errorf("%s plugin %s: %w", kind, path, err)
	}
	return p, closerFunc(func() error { client.Kill(); return nil }), nil
}

// Init configures a dispensed plugin client (what goplugin's Dispense
// returned) and returns it as T.
func Init[T any](ctx context.Context, raw any, cfg plugin.Config) (T, error) {
	var zero T
	in, ok := raw.(initer)
	if !ok {
		return zero, fmt.Errorf("grpcadapter: %T is not a plugin client", raw)
	}
	if cfg == nil {
		cfg = plugin.Config{}
	}
	js, err := json.Marshal(cfg)
	if err != nil {
		return zero, fmt.Errorf("encode config: %w", err)
	}
	if err := in.init(ctx, js); err != nil {
		return zero, err
	}
	p, ok := raw.(T)
	if !ok {
		return zero, fmt.Errorf("grpcadapter: %T does not implement %T", raw, (*T)(nil))
	}
	return p, nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// initer is implemented by every client: it sends Init and caches what
// the interface returns without a context (Info, keys).
type initer interface {
	init(ctx context.Context, configJSON []byte) error
}

// initGate holds the plugin built by Init on the plugin side.
type initGate[T any] struct {
	factory plugin.Factory[T]
	impl    T
	ready   bool
}

// init builds the plugin in the plugin process. Its secrets come from the
// environment the host started it with (ADR 0038).
func (g *initGate[T]) init(ctx context.Context, req *pb.InitRequest) (*pb.InitResponse, error) {
	if g.factory == nil {
		return nil, status.Error(codes.Internal, "no factory")
	}
	var cfg plugin.Config
	if len(req.GetConfigJson()) > 0 {
		if err := json.Unmarshal(req.GetConfigJson(), &cfg); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "config: %v", err)
		}
	}
	impl, err := g.factory(ctx, cfg, plugin.Host{})
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	g.impl, g.ready = impl, true
	return &pb.InitResponse{}, nil
}

func (g *initGate[T]) get() (T, error) {
	if !g.ready {
		var zero T
		return zero, status.Error(codes.FailedPrecondition, "plugin not initialized")
	}
	return g.impl, nil
}

// grpcOnly marks a go-plugin plugin as gRPC only.
type grpcOnly struct {
	goplugin.NetRPCUnsupportedPlugin
}

// errSentinels are the errors that cross the process boundary by
// identity; anything else arrives as a plain error with the same text.
var errSentinels = []struct {
	reason string
	code   codes.Code
	err    error
}{
	{"NOT_EXIST", codes.NotFound, os.ErrNotExist},
	{"SANDBOX_NOT_SUPPORTED", codes.Unimplemented, sandbox.ErrNotSupported},
	{"RESUME_NOT_SUPPORTED", codes.Unimplemented, harness.ErrResumeNotSupported},
	{"BRANCH_NOT_FOUND", codes.NotFound, scm.ErrBranchNotFound},
	{"SCM_NOT_FOUND", codes.NotFound, scm.ErrNotFound},
	{"SCM_NOT_SUPPORTED", codes.Unimplemented, scm.ErrNotSupported},
	{"IGNORED_EVENT", codes.FailedPrecondition, scm.ErrIgnoredEvent},
	{"TOKEN_NOT_HELD", codes.FailedPrecondition, scm.ErrTokenNotHeld},
	{"UNKNOWN_KEY", codes.NotFound, gateway.ErrUnknownKey},
}

// reasonPrefix starts the status message of a sentinel error; the client
// strips it and wraps the sentinel again.
const reasonPrefix = "bloomery:"

// toStatus converts an implementation error into a gRPC status error.
func toStatus(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	for _, s := range errSentinels {
		if errors.Is(err, s.err) {
			return status.Error(s.code, reasonPrefix+s.reason+":"+err.Error())
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	}
	return status.Error(codes.Unknown, err.Error())
}

// fromStatus converts a gRPC error from the plugin back into a Go error
// that matches the interface's sentinels with errors.Is.
func fromStatus(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	msg := st.Message()
	for _, s := range errSentinels {
		p := reasonPrefix + s.reason + ":"
		if len(msg) >= len(p) && msg[:len(p)] == p {
			return &remoteError{msg: msg[len(p):], sentinel: s.err}
		}
	}
	switch st.Code() {
	case codes.Canceled:
		return fmt.Errorf("plugin: %s: %w", msg, context.Canceled)
	case codes.DeadlineExceeded:
		return fmt.Errorf("plugin: %s: %w", msg, context.DeadlineExceeded)
	}
	return fmt.Errorf("plugin: %s", msg)
}

// remoteError keeps the plugin's message and matches its sentinel.
type remoteError struct {
	msg      string
	sentinel error
}

func (e *remoteError) Error() string { return e.msg }
func (e *remoteError) Unwrap() error { return e.sentinel }
