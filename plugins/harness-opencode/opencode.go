// Package harnessopencode is the builtin `opencode` harness (DESIGN §15.2,
// ADR 0074): it runs OpenCode (`opencode run --format json`) inside the
// sandbox and resumes its sessions. It may only import pkg/.
//
// Checked against opencode 1.19.6. What it adds over the `cli` profile
// (examples/harnesses/opencode.yaml, ADR 0072):
//
//   - allowed tools mapped to OpenCode's `permission` setting, with
//     command patterns for Bash (permission.go); everything else denied;
//   - the system prompt and the node's outputsSchema as instructions
//     (`instructions`), not glued to the prompt;
//   - maxTurns as the agent's step limit;
//   - limits and prices of gateway models (`models`), so OpenCode reports
//     the cost itself.
//
// OpenCode's configuration is passed inline (OPENCODE_CONFIG_CONTENT) and
// reads the gateway key from the environment, so no file holds it. XDG_*
// put its configuration, sessions and caches in the harness state
// directory. The prompt goes on stdin.
package harnessopencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness/harnesskit"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the harness's registry name.
const Name = "opencode"

// Version is the plugin version.
const Version = "0.1.0"

const (
	homeDir = harness.StateDir + "/opencode"
	// configHome is XDG_CONFIG_HOME; OpenCode reads skills from its
	// opencode/skills.
	configHome   = homeDir + "/config"
	skillsDir    = configHome + "/opencode/skills"
	instructions = homeDir + "/instructions.md"
	keyEnv       = "BLOOMERY_GATEWAY_KEY"
	provider     = "bloomery"
	preparedTTL  = 48 * time.Hour
)

// xdg are the directories OpenCode keeps its files in, under homeDir.
var xdg = map[string]string{
	"XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache",
}

// Config is the plugin configuration (runner.yaml harnessConfig.opencode).
type Config struct {
	// Command is the CLI inside the sandbox; default ["opencode"].
	Command []string `json:"command,omitempty"`
	// Env is added to every invocation (no secrets).
	Env map[string]string `json:"env,omitempty"`
	// Models describes gateway models by the name tasks use.
	Models map[string]harnesskit.Model `json:"models,omitempty"`
}

func init() {
	harness.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (harness.Harness, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c)
	})
}

// Harness is the OpenCode harness. What Prepare received is kept per
// sandbox id, in memory only.
type Harness struct {
	cfg Config

	mu       sync.Mutex
	prepared map[string]prepared
}

type prepared struct {
	cfg        harness.Config
	permission ordered
	at         time.Time
}

// New checks the configuration and returns the harness.
func New(cfg Config) (*Harness, error) {
	if len(cfg.Command) == 0 {
		cfg.Command = []string{"opencode"}
	}
	for name, m := range cfg.Models {
		if err := m.Validate(); err != nil {
			return nil, fmt.Errorf("opencode: models.%s: %w", name, err)
		}
	}
	for k := range cfg.Env {
		if _, ok := xdg[k]; ok || k == keyEnv || strings.HasPrefix(k, "OPENCODE_CONFIG") {
			return nil, fmt.Errorf("opencode: env %s is set by the harness", k)
		}
	}
	return &Harness{cfg: cfg, prepared: map[string]prepared{}}, nil
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Version: Version, SupportsResume: true, SupportsMCP: true, SupportsSkills: true}
}

// Prepare maps the allowed tools, unpacks skills and remembers the run
// settings for this sandbox.
func (h *Harness) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	perm, err := permission(cfg.AllowedTools)
	if err != nil {
		return fmt.Errorf("opencode: %w", err)
	}
	if err := harnesskit.CheckMCPServers(cfg.MCPServers); err != nil {
		return fmt.Errorf("opencode: %w", err)
	}
	files, err := harnesskit.SkillFiles(skillsDir, cfg.Skills)
	if err != nil {
		return fmt.Errorf("opencode: %w", err)
	}
	files = append(files, sandbox.File{Path: homeDir + "/.keep", Mode: 0o644})
	if err := sb.PutFiles(ctx, files); err != nil {
		return fmt.Errorf("opencode: prepare: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for id, p := range h.prepared {
		if now.Sub(p.at) > preparedTTL {
			delete(h.prepared, id)
		}
	}
	h.prepared[sb.ID()] = prepared{cfg: cfg, permission: perm, at: now}
	return nil
}

// Run implements harness.Harness.
func (h *Harness) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	return h.invoke(ctx, sb, "", req)
}

// Resume implements harness.Harness.
func (h *Harness) Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	if sessionID == "" {
		return harness.RunResult{}, errors.New("opencode: resume needs a session id")
	}
	return h.invoke(ctx, sb, sessionID, req)
}

// model is the --model value: the gateway's model under the harness's
// provider, else the task's model as OpenCode names it (provider/model).
func model(cfg harness.Config) string {
	if cfg.GatewayURL != "" && cfg.Model != "" {
		return provider + "/" + cfg.Model
	}
	return cfg.Model
}

// instructionText is what OpenCode is told beyond the prompt: the system
// prompt and the outputs schema; "" when there is nothing.
func instructionText(cfg harness.Config, systemPrompt string) (string, error) {
	text := systemPrompt
	if cfg.OutputsSchema != nil {
		raw, err := json.MarshalIndent(cfg.OutputsSchema, "", "  ")
		if err != nil {
			return "", fmt.Errorf("outputs schema: %w", err)
		}
		text += "\n\nWrite the task's outputs to " + harness.OutputsFile +
			" as one JSON object that matches this JSON Schema:\n\n```json\n" + string(raw) + "\n```\n"
	}
	return strings.TrimSpace(text), nil
}

// configContent is OPENCODE_CONFIG_CONTENT for one invocation. It holds no
// secret: the key is read from the environment.
func (h *Harness) configContent(p prepared, withInstructions bool) ([]byte, error) {
	c := ordered{{"autoupdate", false}, {"share", "disabled"}}
	if p.cfg.GatewayURL != "" {
		m := map[string]any{}
		if info, ok := h.cfg.Models[p.cfg.Model]; ok {
			if info.ContextWindow > 0 || info.MaxOutputTokens > 0 {
				m["limit"] = map[string]any{"context": info.ContextWindow, "output": info.MaxOutputTokens}
			}
			if pr := info.Pricing; pr != nil {
				m["cost"] = map[string]any{"input": pr.Input, "output": pr.Output, "cache_read": pr.CachedInput}
			}
		}
		c = append(c, rule{"provider", map[string]any{provider: map[string]any{
			"npm": "@ai-sdk/openai-compatible", "name": "Bloomery gateway",
			"options": map[string]any{"baseURL": openAIBase(p.cfg.GatewayURL), "apiKey": "{env:" + keyEnv + "}"},
			"models":  map[string]any{p.cfg.Model: m},
		}}})
	}
	if p.permission != nil {
		c = append(c, rule{"permission", p.permission})
	}
	if p.cfg.MaxTurns > 0 {
		c = append(c, rule{"agent", map[string]any{"build": map[string]any{"steps": p.cfg.MaxTurns}}})
	}
	if len(p.cfg.MCPServers) > 0 {
		mcp, err := harnesskit.OpenCodeMCP(p.cfg.MCPServers)
		if err != nil {
			return nil, err
		}
		c = append(c, rule{"mcp", mcp})
	}
	if withInstructions {
		c = append(c, rule{"instructions", []string{instructions}})
	}
	return json.Marshal(c)
}

// openAIBase is the gateway's OpenAI-compatible base URL, ending in /v1.
func openAIBase(u string) string {
	u = strings.TrimRight(u, "/")
	if strings.HasSuffix(u, "/v1") {
		return u
	}
	return u + "/v1"
}

// env is the CLI environment. XDG_* are relative here; the shell makes
// them absolute.
func (h *Harness) env(p prepared, content []byte, req harness.RunRequest) map[string]string {
	env := map[string]string{
		"OPENCODE_DISABLE_MODELS_FETCH":    "true",
		"OPENCODE_DISABLE_AUTOUPDATE":      "true",
		"OPENCODE_DISABLE_LSP_DOWNLOAD":    "true",
		"OPENCODE_DISABLE_DEFAULT_PLUGINS": "true",
	}
	maps.Copy(env, h.cfg.Env)
	env["OPENCODE_CONFIG_CONTENT"] = string(content)
	if p.cfg.VirtualKey != "" {
		env[keyEnv] = p.cfg.VirtualKey
	}
	maps.Copy(env, req.Env)
	return env
}

// script sets XDG_* under the workspace, then runs the CLI.
const script = `export XDG_CONFIG_HOME="$PWD/` + configHome + `" XDG_DATA_HOME="$PWD/` + homeDir + `/data" ` +
	`XDG_STATE_HOME="$PWD/` + homeDir + `/state" XDG_CACHE_HOME="$PWD/` + homeDir + `/cache"; exec "$0" "$@"`

func (h *Harness) invoke(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	h.mu.Lock()
	p, ok := h.prepared[sb.ID()]
	h.mu.Unlock()
	if !ok {
		return harness.RunResult{}, errors.New("opencode: Prepare was not called for this sandbox")
	}
	text, err := instructionText(p.cfg, req.SystemPrompt)
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("opencode: %w", err)
	}
	// Written every time, so what the agent changed in an earlier round is
	// undone.
	if err := sb.PutFiles(ctx, []sandbox.File{{Path: instructions, Mode: 0o644, Data: []byte(text)}}); err != nil {
		return harness.RunResult{}, fmt.Errorf("opencode: %w", err)
	}
	content, err := h.configContent(p, text != "")
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("opencode: %w", err)
	}
	args := []string{"run", "--format", "json"}
	if m := model(p.cfg); m != "" {
		args = append(args, "--model", m)
	}
	if sessionID != "" {
		args = append(args, "--session", sessionID)
	}
	cmd := append(append([]string{"sh", "-c", script}, h.cfg.Command...), args...)
	ev := newEvents()
	errOut := &harnesskit.Stderr{W: req.Stderr}
	res, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: cmd, Env: h.env(p, content, req), Stdin: strings.NewReader(req.Prompt), Stdout: ev.lines, Stderr: errOut,
	})
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("opencode: %w", err)
	}
	ev.lines.Flush()
	sid := ev.sessionID
	if sid == "" {
		sid = sessionID
	}
	report(req.Stdout, res.ExitCode, ev, sid)
	if ev.lines.Objects == 0 {
		if res.ExitCode == 0 {
			return harness.RunResult{}, errors.New("opencode: the CLI printed no JSON events")
		}
		return harness.RunResult{ExitCode: res.ExitCode, SessionID: sessionID, BudgetExceeded: errOut.BudgetRefusal()}, nil
	}
	exit := res.ExitCode
	if exit == 0 && ev.failed {
		exit = 1
	}
	return harness.RunResult{ExitCode: exit, SessionID: sid, Usage: ev.usage,
		BudgetExceeded: exit != 0 && (ev.budgetRefused || errOut.BudgetRefusal())}, nil
}

// report writes one summary line to the task log, and OpenCode's error
// messages, which say why a run failed and hold no file contents.
func report(w io.Writer, exit int, ev *events, sid string) {
	if w == nil {
		return
	}
	for _, e := range ev.errors {
		_, _ = fmt.Fprintf(w, "opencode: error: %s\n", e)
	}
	if ev.denied > 0 {
		_, _ = fmt.Fprintf(w, "opencode: %d tool call(s) denied by the allowed tools\n", ev.denied)
	}
	if sid == "" {
		sid = "-"
	}
	_, _ = fmt.Fprintf(w, "opencode: exit %d, %d input / %d output tokens, $%.4f, session %s\n",
		exit, ev.usage.InputTokens, ev.usage.OutputTokens, ev.usage.CostUSD, sid)
}
