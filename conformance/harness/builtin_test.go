package harness

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
)

// configs gives builtins that call a real agent a fake one with the same
// interface; the real CLI is tested behind the realagent tag.
func configs(t *testing.T) map[string]plugin.Config {
	fake, err := filepath.Abs("../../plugins/harness-claudecode/testdata/fake-claude")
	require.NoError(t, err)
	agent, err := filepath.Abs("../../plugins/harness-cli/testdata/fake-agent")
	require.NoError(t, err)
	return map[string]plugin.Config{
		"claude-code": {"command": []any{fake}},
		// A profile shaped like examples/harnesses/codex.yaml.
		"cli": {
			"command":    []any{agent},
			"args":       []any{[]any{"exec", "--json"}, []any{"--model", "${model}"}},
			"resumeArgs": []any{[]any{"exec", "--json", "resume", "${session}"}},
			"env":        map[string]any{"AGENT_HOME": "${stateDir}/agent", "CODEX_API_KEY": "${gatewayKey}"},
			"output": map[string]any{"format": "jsonl", "sessionID": []any{"thread_id"},
				"inputTokens": []any{"usage.input_tokens"}, "outputTokens": []any{"usage.output_tokens"}},
		},
	}
}

func TestBuiltinHarnesses(t *testing.T) {
	sp, err := sandbox.Builtins.New(t.Context(), "process", nil, plugin.Host{})
	require.NoError(t, err)
	cfgs := configs(t)
	for _, name := range harness.Builtins.Names() {
		t.Run(name, func(t *testing.T) {
			h, err := harness.Builtins.New(t.Context(), name, cfgs[name], plugin.Host{})
			require.NoError(t, err)
			sb, err := sp.Create(t.Context(), sandbox.Spec{
				Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
			Run(t, h, sb)
			t.Run("over grpc", func(t *testing.T) {
				h := grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (harness.Harness, error) {
					return harness.Builtins.New(ctx, name, c, host)
				}, cfgs[name])
				sb, err := sp.Create(t.Context(), sandbox.Spec{
					Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
				Run(t, h, sb)
			})
		})
	}
}

// A run the model gateway stopped with the budget spent says so across
// the plugin protocol too (ADR 0073).
func TestBudgetRefusalOverGRPC(t *testing.T) {
	fake, err := filepath.Abs("../../plugins/harness-claudecode/testdata/fake-claude")
	require.NoError(t, err)
	cfg := plugin.Config{"command": []any{fake}, "env": map[string]any{"FAKE_CLAUDE": "budget"}}
	h := grpcadapter.Connect(t, func(ctx context.Context, c plugin.Config, host plugin.Host) (harness.Harness, error) {
		return harness.Builtins.New(ctx, "claude-code", c, host)
	}, cfg)
	sp, err := sandbox.Builtins.New(t.Context(), "process", nil, plugin.Host{})
	require.NoError(t, err)
	sb, err := sp.Create(t.Context(), sandbox.Spec{
		Workdir: "/workspace", Mounts: []sandbox.Mount{{Source: t.TempDir(), Target: "/workspace"}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sb.Destroy(context.Background()) })
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{}))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "p"})
	require.NoError(t, err)
	require.Equal(t, 1, res.ExitCode)
	require.True(t, res.BudgetExceeded)
}
