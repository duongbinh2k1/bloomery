package harnesscli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// example reads a runner.yaml fragment from examples/harnesses and returns
// its harness name and configuration.
func example(t *testing.T, file string) (string, plugin.Config) {
	t.Helper()
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	var frag struct {
		Harnesses      []string                  `yaml:"harnesses"`
		HarnessPlugins map[string]string         `yaml:"harnessPlugins"`
		HarnessConfig  map[string]map[string]any `yaml:"harnessConfig"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &frag))
	require.Len(t, frag.Harnesses, 1, file)
	name := frag.Harnesses[0]
	require.Equal(t, Name, frag.HarnessPlugins[name], file)
	return name, plugin.Config(frag.HarnessConfig[name])
}

// The shipped profiles load, and the Codex one runs and resumes against a
// fake CLI shaped like `codex exec --json`.
func TestExampleProfiles(t *testing.T) {
	files, err := filepath.Glob("../../examples/harnesses/*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		name, cfg := example(t, f)
		t.Run(name, func(t *testing.T) {
			_, err := harness.Builtins.New(t.Context(), Name, cfg, plugin.Host{})
			require.NoError(t, err)
		})
	}

	_, cfg := example(t, "../../examples/harnesses/codex.yaml")
	cfg["command"] = []any{fakeAgent(t)}
	h, err := harness.Builtins.New(t.Context(), Name, cfg, plugin.Host{})
	require.NoError(t, err)
	require.True(t, h.Info().SupportsResume)
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, harness.Config{
		Model: "gpt-5", GatewayURL: "http://gateway.invalid", VirtualKey: "sk-virtual",
		MCPServers: []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid/docs"}},
		Skills:     []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}},
	}))
	codexHome := filepath.Join(ws, harness.StateDir, "codex")
	require.FileExists(t, filepath.Join(codexHome, "config.toml"))
	require.FileExists(t, filepath.Join(codexHome, "skills/pdf/SKILL.md"))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "go"})
	require.NoError(t, err)
	require.Equal(t, "thr-0001", res.SessionID)
	_, err = h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)
	calls := read(t, filepath.Join(ws, harness.StateDir, "fake/calls.log"))
	require.Contains(t, calls, `args=exec --json --skip-git-repo-check --sandbox workspace-write --model gpt-5 -c openai_base_url="http://gateway.invalid"`+"\n")
	require.Contains(t, calls, `-c openai_base_url="http://gateway.invalid" resume thr-0001`+"\n")
}
