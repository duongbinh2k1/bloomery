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

// replaying returns the example profile with its CLI replaced by
// testdata/replay-agent printing output recorded from the real CLI
// (testdata/output); the profile's arguments follow the recording.
func replaying(t *testing.T, name, recording string) harness.Harness {
	t.Helper()
	_, cfg := example(t, "../../examples/harnesses/"+name+".yaml")
	bin, err := filepath.Abs("testdata/replay-agent")
	require.NoError(t, err)
	out, err := filepath.Abs("testdata/output/" + recording)
	require.NoError(t, err)
	cfg["command"] = []any{bin, out}
	h, err := harness.Builtins.New(t.Context(), Name, cfg, plugin.Host{})
	require.NoError(t, err)
	return h
}

// The shipped profiles load. Each one then runs against the output its
// real CLI printed (recorded with the versions named in the profiles), so
// a profile that no longer reads its CLI fails here, without the CLI.
func TestExampleProfiles(t *testing.T) {
	files, err := filepath.Glob("../../examples/harnesses/*.yaml")
	require.NoError(t, err)
	require.Len(t, files, 6)
	for _, f := range files {
		name, cfg := example(t, f)
		t.Run(name, func(t *testing.T) {
			_, err := harness.Builtins.New(t.Context(), Name, cfg, plugin.Host{})
			require.NoError(t, err)
		})
	}
}

// gw is what the runner passes from the lease: gateway and virtual key.
var gw = harness.Config{Model: "deepseek-flash-openai", GatewayURL: "http://gateway.invalid", VirtualKey: "sk-virtual"}

func TestExampleCodex(t *testing.T) {
	h := replaying(t, "codex", "codex.jsonl")
	require.Equal(t, harness.Info{Name: Name, Version: "codex-cli-0.177.4", SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())
	sb, ws := box(t)
	cfg := gw
	cfg.MCPServers = []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid/docs"}}
	cfg.Skills = []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}}
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))
	codexHome := filepath.Join(ws, harness.StateDir, "codex")
	require.FileExists(t, filepath.Join(codexHome, "config.toml"))
	require.FileExists(t, filepath.Join(codexHome, "skills/pdf/SKILL.md"))

	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "add hello"})
	require.NoError(t, err)
	// A reconnect `error` event the run survived does not fail it; input
	// tokens already include the cached ones.
	require.Equal(t, harness.RunResult{SessionID: "01a26df0-9959-7ed0-98f8-79da655f2f81",
		Usage: harness.Usage{InputTokens: 16232, OutputTokens: 92}}, res)
	_, err = h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	opts := "exec --json --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox --model deepseek-flash-openai -c openai_base_url=\"http://gateway.invalid/v1\""
	require.Contains(t, log, "args="+opts+"\n")
	require.Contains(t, log, "args="+opts+" resume 01a26df0-9959-7ed0-98f8-79da655f2f81\n")
	require.Contains(t, log, "env CODEX_API_KEY=<key>\n")
	require.Regexp(t, `env CODEX_HOME=/\S+/\.bloomery/harness/codex\n`, log, "absolute")
	require.Contains(t, log, "stdin=add hello\n")
}

func TestExampleGemini(t *testing.T) {
	h := replaying(t, "gemini", "gemini.jsonl")
	require.True(t, h.Info().SupportsResume)
	require.True(t, h.Info().SupportsSkills)
	require.False(t, h.Info().SupportsMCP)
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, gw))
	settings := read(t, filepath.Join(ws, harness.StateDir, "gemini/.gemini/settings.json"))
	require.Contains(t, settings, `"selectedType": "gemini-api-key"`)
	require.Contains(t, settings, `"AGENTS.md"`)

	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "reply ok"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{SessionID: "ac87fd2e-5493-44b4-aa60-8a9e0752dfda",
		Usage: harness.Usage{InputTokens: 10962, OutputTokens: 2}}, res)
	_, err = h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	opts := "-p  --output-format stream-json --approval-mode yolo --skip-trust --model deepseek-flash-openai"
	require.Contains(t, log, "args="+opts+"\n")
	require.Contains(t, log, "args="+opts+" --resume ac87fd2e-5493-44b4-aa60-8a9e0752dfda\n")
	require.Contains(t, log, "env GEMINI_API_KEY=<key>\n")
	require.Contains(t, log, "env GOOGLE_GEMINI_BASE_URL=http://gateway.invalid\n")
	require.Regexp(t, `env GEMINI_CLI_HOME=/\S+/\.bloomery/harness/gemini\n`, log, "absolute")
	require.Contains(t, log, "stdin=reply ok\n")
}

func TestExampleOpenCode(t *testing.T) {
	h := replaying(t, "opencode", "opencode.jsonl")
	require.Equal(t, harness.Info{Name: Name, Version: "opencode-1.19.6", SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())
	sb, ws := box(t)
	cfg := gw
	cfg.MCPServers = []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid/docs"}}
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))
	require.Contains(t, read(t, filepath.Join(ws, harness.StateDir, "opencode/config/opencode/opencode.json")), `"remote"`)

	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "add hello"})
	require.NoError(t, err)
	// input excludes the cache: 175 + 7168 + 257 + 7168.
	require.Equal(t, harness.RunResult{SessionID: "ses_d92044209ffeK5l9gTHwPCsfZW",
		Usage: harness.Usage{InputTokens: 14768, OutputTokens: 69}}, res)
	_, err = h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	require.Contains(t, log, "args=run --format json --model bloomery/deepseek-flash-openai\n")
	require.Contains(t, log, "args=run --format json --model bloomery/deepseek-flash-openai --session ses_d92044209ffeK5l9gTHwPCsfZW\n")
	require.Contains(t, log, "env OPENCODE_GATEWAY_KEY=<key>\n")
	require.Contains(t, log, `"baseURL":"http://gateway.invalid/v1","apiKey":"{env:OPENCODE_GATEWAY_KEY}"},"models":{"deepseek-flash-openai":{}}`)
	require.Regexp(t, `env XDG_CONFIG_HOME=/\S+/\.bloomery/harness/opencode/config\n`, log, "absolute")
	require.NotContains(t, log, "sk-virtual")
}

func TestExampleAider(t *testing.T) {
	h := replaying(t, "aider", "aider.txt")
	require.Equal(t, harness.Info{Name: Name, Version: "aider-0.86.2"}, h.Info())
	sb, ws := box(t)
	require.NoError(t, h.Prepare(t.Context(), sb, gw))
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "add hello"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{}, res)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	require.Contains(t, log, "args=--yes-always --no-git --no-check-update --no-pretty --no-stream --no-show-model-warnings --analytics-disable --map-tokens 0 --input-history-file .bloomery/harness/aider.input.history"+
		" --chat-history-file .bloomery/harness/aider.chat.history.md --model openai/deepseek-flash-openai --message add hello\n")
	require.Contains(t, log, "env OPENAI_API_BASE=http://gateway.invalid/v1\n")
	require.Contains(t, log, "env OPENAI_API_KEY=<key>\n")
	require.Contains(t, log, "stdin=\n")
}

func TestExampleGoose(t *testing.T) {
	h := replaying(t, "goose", "goose.jsonl")
	require.Equal(t, harness.Info{Name: Name, Version: "goose-1.63.0", SupportsSkills: true}, h.Info())
	sb, ws := box(t)
	cfg := gw
	cfg.MaxTurns = 5
	cfg.Skills = []harness.Skill{{Name: "pdf", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("# PDF")}}}}
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))
	require.FileExists(t, filepath.Join(ws, harness.StateDir, "goose/config/goose/skills/pdf/SKILL.md"))

	// The banner before the events is skipped; input tokens already
	// include the cached ones.
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "add hello", SystemPrompt: "be brief"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{Usage: harness.Usage{InputTokens: 8756, OutputTokens: 70}}, res)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	require.Contains(t, log, "args=run --no-session --output-format stream-json -i - --provider openai --model deepseek-flash-openai --system be brief --max-turns 5\n")
	require.Contains(t, log, "env OPENAI_API_KEY=<key>\n")
	require.Contains(t, log, "env OPENAI_HOST=http://gateway.invalid\n")
	require.Regexp(t, `env XDG_CONFIG_HOME=/\S+/\.bloomery/harness/goose/config\n`, log, "absolute")
	require.Contains(t, log, "stdin=add hello\n")
}

func TestExampleCopilot(t *testing.T) {
	h := replaying(t, "copilot", "copilot.jsonl")
	require.Equal(t, harness.Info{Name: Name, Version: "copilot-1.0.127", SupportsResume: true, SupportsMCP: true, SupportsSkills: true}, h.Info())
	sb, ws := box(t)
	cfg := gw
	cfg.MCPServers = []harness.MCPServer{{Name: "docs", URL: "http://mcp.invalid/docs"}}
	require.NoError(t, h.Prepare(t.Context(), sb, cfg))
	require.Contains(t, read(t, filepath.Join(ws, harness.StateDir, "copilot/mcp-config.json")), `"mcpServers"`)

	// Copilot reports output tokens only: 59 + 41 + 17.
	res, err := h.Run(t.Context(), sb, harness.RunRequest{Prompt: "add hello", SystemPrompt: "be brief"})
	require.NoError(t, err)
	require.Equal(t, harness.RunResult{SessionID: "56836bd3-927d-4d44-a404-a14dccf0dc81",
		Usage: harness.Usage{OutputTokens: 117}}, res)
	_, err = h.Resume(t.Context(), sb, res.SessionID, harness.RunRequest{Prompt: "again"})
	require.NoError(t, err)

	log := read(t, filepath.Join(ws, harness.StateDir, "replay.log"))
	opts := " --output-format json --allow-all-tools --no-ask-user --model deepseek-flash-openai"
	require.Contains(t, log, "args=-p be brief\n\nadd hello"+opts+"\n", "no system prompt flag: it goes before the prompt")
	require.Contains(t, log, "args=-p again"+opts+" --resume=56836bd3-927d-4d44-a404-a14dccf0dc81\n")
	require.Contains(t, log, "env COPILOT_PROVIDER_API_KEY=<key>\n")
	require.Contains(t, log, "env COPILOT_PROVIDER_BASE_URL=http://gateway.invalid/v1\n")
	require.Regexp(t, `env COPILOT_HOME=/\S+/\.bloomery/harness/copilot\n`, log, "absolute")
	require.NotContains(t, log, "sk-virtual")
}
