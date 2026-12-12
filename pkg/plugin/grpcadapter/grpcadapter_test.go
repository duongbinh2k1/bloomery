package grpcadapter_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// buildExample builds the example sandbox plugin once per test.
func buildExample(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "sandbox-echo")
	out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../../examples/plugins/sandbox-echo").CombinedOutput()
	require.NoError(t, err, string(out))
	return bin
}

func TestPluginCrashFailsCallsNotHost(t *testing.T) {
	p, closer, err := grpcadapter.Launch[sandbox.Provider](t.Context(), buildExample(t), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closer.Close() })
	require.Equal(t, "echo", p.Info().Name)

	sb, err := p.Create(t.Context(), sandbox.Spec{Workdir: "/w", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/w"}}})
	require.NoError(t, err)
	// The command's parent is the plugin process: kill it.
	_, _ = sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"sh", "-c", "kill -9 $PPID; sleep 5"}})
	_, err = sb.Exec(t.Context(), sandbox.ExecRequest{Cmd: []string{"true"}})
	require.Error(t, err, "calls fail once the plugin is gone")
	_, err = p.Create(t.Context(), sandbox.Spec{})
	require.Error(t, err)
}

func TestPluginEnvironmentIsMinimal(t *testing.T) {
	t.Setenv("BLOOMERY_DATABASE_URL", "postgres://secret")
	t.Setenv("PLUGIN_TOKEN", "for-the-plugin")
	bin := filepath.Join(t.TempDir(), "envdump.sh")
	// A fake plugin that dumps its environment to a file and exits fails
	// the handshake; that is fine, the file shows what it was given.
	dump := filepath.Join(t.TempDir(), "env")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nenv > "+dump+"\n"), 0o755))
	_, _, err := grpcadapter.Launch[sandbox.Provider](t.Context(), bin, nil, grpcadapter.WithEnv("PLUGIN_TOKEN"))
	require.Error(t, err)
	env, err := os.ReadFile(dump)
	require.NoError(t, err)
	require.NotContains(t, string(env), "postgres://secret")
	require.Contains(t, string(env), "PLUGIN_TOKEN=for-the-plugin")
	require.Contains(t, string(env), "BLOOMERY_PLUGIN=")
}

func TestLaunchRejectsUnknownInterface(t *testing.T) {
	_, _, err := grpcadapter.Launch[error](t.Context(), "/bin/true", nil)
	require.ErrorContains(t, err, "unsupported plugin interface")
}

func TestInitErrorsReachTheHost(t *testing.T) {
	_, closer, err := grpcadapter.Launch[sandbox.Provider](t.Context(), buildExample(t), plugin.Config{"typo": 1})
	if closer != nil {
		_ = closer.Close()
	}
	require.ErrorContains(t, err, "typo")
}

// fakes for the sentinel round trip.
type errGateway struct{ err error }

func (g errGateway) Info() gateway.Info { return gateway.Info{Name: "err"} }
func (g errGateway) IssueKey(context.Context, gateway.KeyRequest) (gateway.Key, error) {
	return gateway.Key{}, g.err
}
func (g errGateway) Usage(context.Context, string) (gateway.Usage, error) {
	return gateway.Usage{}, g.err
}
func (g errGateway) RevokeKey(context.Context, string) error { return g.err }

func TestSentinelErrorsCrossTheBoundary(t *testing.T) {
	for _, sentinel := range []error{gateway.ErrUnknownKey, scm.ErrBranchNotFound, scm.ErrIgnoredEvent,
		sandbox.ErrNotSupported, harness.ErrResumeNotSupported, os.ErrNotExist} {
		t.Run(sentinel.Error(), func(t *testing.T) {
			g := grpcadapter.Connect(t, func(context.Context, plugin.Config, plugin.Host) (gateway.Gateway, error) {
				return errGateway{err: errors.Join(errors.New("context"), sentinel)}, nil
			}, nil)
			_, err := g.Usage(t.Context(), "k")
			require.ErrorIs(t, err, sentinel)
			require.Contains(t, err.Error(), "context")
		})
	}
	g := grpcadapter.Connect(t, func(context.Context, plugin.Config, plugin.Host) (gateway.Gateway, error) {
		return errGateway{err: errors.New("boom")}, nil
	}, nil)
	err := g.RevokeKey(t.Context(), "k")
	require.ErrorContains(t, err, "boom")
	require.False(t, errors.Is(err, gateway.ErrUnknownKey))
}

func TestExecStreamsLargeOutputAndStdin(t *testing.T) {
	p, closer, err := grpcadapter.Launch[sandbox.Provider](t.Context(), buildExample(t), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = closer.Close() })
	sb, err := p.Create(t.Context(), sandbox.Spec{Workdir: "/w", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/w"}}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	in := strings.Repeat("0123456789abcdef", 64<<10) // 1 MiB, many chunks
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"cat"}, Stdin: strings.NewReader(in), Stdout: &out})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode)
	require.Equal(t, in, out.String())
}
