// Package harnesscodex is the builtin `codex` harness (DESIGN §15.2, ADR
// 0074): it runs the OpenAI Codex CLI (`codex exec --json`) inside the
// sandbox and resumes its threads. It may only import pkg/.
//
// Checked against codex-cli 0.177.4. What it adds over the `cli` profile
// (examples/harnesses/codex.yaml, ADR 0072):
//
//   - allowed tools enforced by a PreToolUse hook and per-server
//     `enabled_tools` (tools.go); entries Codex cannot enforce are refused;
//   - the node's outputsSchema passed as --output-schema, the final answer
//     returned as the run's outputs;
//   - the gateway as a custom provider (`model_providers.bloomery`, key in
//     the environment, no WebSocket), the system prompt as
//     `developer_instructions`, and limits, reasoning effort and prices of
//     gateway models Codex does not know (`models`);
//   - a cost computed from those prices, since Codex reports none.
//
// CODEX_HOME is the harness state directory's codex/, so sessions, skills
// and configuration stay out of the commit. The prompt goes on stdin.
package harnesscodex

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
const Name = "codex"

// Version is the plugin version.
const Version = "0.1.0"

const (
	homeDir    = harness.StateDir + "/codex"
	configFile = homeDir + "/config.toml"
	hooksFile  = homeDir + "/hooks.json"
	skillsDir  = homeDir + "/skills"
	schemaFile = harness.StateDir + "/codex-outputs.schema.json"
	// preparedTTL bounds how long an unused Prepare is remembered.
	preparedTTL = 48 * time.Hour
)

// Config is the plugin configuration (runner.yaml harnessConfig.codex).
type Config struct {
	// Command is the CLI inside the sandbox; default ["codex"].
	Command []string `json:"command,omitempty"`
	// Env is added to every invocation (no secrets: the gateway key is
	// passed for you).
	Env map[string]string `json:"env,omitempty"`
	// Models describes gateway models by the name tasks use.
	Models map[string]Model `json:"models,omitempty"`
	// IgnoreOutputsSchema leaves the node's outputsSchema out of the CLI
	// call, for a model or gateway that refuses structured output; the
	// agent then writes .bloomery/outputs.json as instructed.
	IgnoreOutputsSchema bool `json:"ignoreOutputsSchema,omitempty"`
}

// Model is what Codex is told about a model it has no metadata for.
type Model struct {
	harnesskit.Model
	// ReasoningEffort is passed as model_reasoning_effort (minimal, low,
	// medium, high, xhigh).
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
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

// Harness is the Codex harness. One instance serves many sandboxes; what
// Prepare received is kept per sandbox id, in memory only, so the gateway
// key is never written into the workspace.
type Harness struct {
	cfg Config

	mu       sync.Mutex
	prepared map[string]prepared
}

type prepared struct {
	cfg   harness.Config
	tools toolPolicy
	at    time.Time
}

// New checks the configuration and returns the harness.
func New(cfg Config) (*Harness, error) {
	if len(cfg.Command) == 0 {
		cfg.Command = []string{"codex"}
	}
	for name, m := range cfg.Models {
		if err := m.Validate(); err != nil {
			return nil, fmt.Errorf("codex: models.%s: %w", name, err)
		}
		switch m.ReasoningEffort {
		case "", "minimal", "low", "medium", "high", "xhigh":
		default:
			return nil, fmt.Errorf("codex: models.%s: reasoningEffort %q: want minimal, low, medium, high or xhigh", name, m.ReasoningEffort)
		}
	}
	for k := range cfg.Env {
		if k == keyEnv || k == "CODEX_HOME" {
			return nil, fmt.Errorf("codex: env %s is set by the harness", k)
		}
	}
	return &Harness{cfg: cfg, prepared: map[string]prepared{}}, nil
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Version: Version, SupportsResume: true, SupportsMCP: true, SupportsSkills: true}
}

// Prepare checks the allowed tools, unpacks skills and remembers the run
// settings for this sandbox. The configuration files are written before
// every invocation.
func (h *Harness) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	tp, err := mapTools(cfg.AllowedTools)
	if err != nil {
		return fmt.Errorf("codex: %w", err)
	}
	if err := harnesskit.CheckMCPServers(cfg.MCPServers); err != nil {
		return fmt.Errorf("codex: %w", err)
	}
	files, err := harnesskit.SkillFiles(skillsDir, cfg.Skills)
	if err != nil {
		return fmt.Errorf("codex: %w", err)
	}
	// Codex refuses a CODEX_HOME that does not exist.
	files = append(files, sandbox.File{Path: homeDir + "/.keep", Mode: 0o644})
	if err := sb.PutFiles(ctx, files); err != nil {
		return fmt.Errorf("codex: prepare: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for id, p := range h.prepared {
		if now.Sub(p.at) > preparedTTL {
			delete(h.prepared, id)
		}
	}
	h.prepared[sb.ID()] = prepared{cfg: cfg, tools: tp, at: now}
	return nil
}

// Run implements harness.Harness.
func (h *Harness) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	return h.invoke(ctx, sb, "", req)
}

// Resume implements harness.Harness.
func (h *Harness) Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	if sessionID == "" {
		return harness.RunResult{}, errors.New("codex: resume needs a session id")
	}
	return h.invoke(ctx, sb, sessionID, req)
}

// useSchema reports whether the node's schema goes to the CLI.
func (h *Harness) useSchema(p prepared) bool {
	return p.cfg.OutputsSchema != nil && !h.cfg.IgnoreOutputsSchema
}

// args builds the CLI arguments after the command.
func (h *Harness) args(p prepared, sessionID string) []string {
	// Codex's own sandbox (bubblewrap) cannot start in an unprivileged
	// container and `codex exec` rejects every approval, so both are off:
	// Bloomery's sandbox is the boundary (ADR 0072).
	args := []string{"exec", "--json", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox"}
	if p.tools.restricted {
		// The hook is the harness's own, rewritten before every run.
		args = append(args, "--dangerously-bypass-hook-trust")
	}
	if p.cfg.Model != "" {
		args = append(args, "--model", p.cfg.Model)
	}
	if h.useSchema(p) {
		args = append(args, "--output-schema", schemaFile)
	}
	if sessionID != "" {
		args = append(args, "resume", sessionID)
	}
	return args
}

// files are what an invocation needs in CODEX_HOME, written each time so
// what an agent changed there in an earlier round is undone.
func (h *Harness) files(p prepared, systemPrompt string) ([]sandbox.File, error) {
	conf, err := h.configTOML(p.cfg, p.tools, systemPrompt)
	if err != nil {
		return nil, err
	}
	files := []sandbox.File{{Path: configFile, Mode: 0o600, Data: []byte(conf)}}
	hooks := []byte("{}\n")
	if p.tools.restricted {
		if hooks, err = hooksJSON(p.tools.allow); err != nil {
			return nil, err
		}
	}
	files = append(files, sandbox.File{Path: hooksFile, Mode: 0o600, Data: hooks})
	if h.useSchema(p) {
		raw, err := json.Marshal(p.cfg.OutputsSchema)
		if err != nil {
			return nil, fmt.Errorf("outputs schema: %w", err)
		}
		files = append(files, sandbox.File{Path: schemaFile, Mode: 0o644, Data: raw})
	}
	return files, nil
}

// env is the CLI environment: plugin env, the key, request env.
func (h *Harness) env(p prepared, req harness.RunRequest) map[string]string {
	env := maps.Clone(h.cfg.Env)
	if env == nil {
		env = map[string]string{}
	}
	if p.cfg.VirtualKey != "" {
		if p.cfg.GatewayURL != "" {
			env[keyEnv] = p.cfg.VirtualKey
		} else {
			env["CODEX_API_KEY"] = p.cfg.VirtualKey
		}
	}
	maps.Copy(env, req.Env)
	return env
}

func (h *Harness) invoke(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	h.mu.Lock()
	p, ok := h.prepared[sb.ID()]
	h.mu.Unlock()
	if !ok {
		return harness.RunResult{}, errors.New("codex: Prepare was not called for this sandbox")
	}
	files, err := h.files(p, req.SystemPrompt)
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("codex: %w", err)
	}
	if err := sb.PutFiles(ctx, files); err != nil {
		return harness.RunResult{}, fmt.Errorf("codex: %w", err)
	}
	h.notes(req.Stdout, p)
	// CODEX_HOME must be absolute; the shell resolves it against the
	// workspace without the harness knowing host or container paths.
	cmd := append([]string{"sh", "-c", `CODEX_HOME="$PWD/` + homeDir + `" exec "$0" "$@"`}, h.cfg.Command...)
	cmd = append(cmd, h.args(p, sessionID)...)
	ev := newEvents()
	errOut := &harnesskit.Stderr{W: req.Stderr}
	res, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: cmd, Env: h.env(p, req), Stdin: strings.NewReader(req.Prompt), Stdout: ev.lines, Stderr: errOut,
	})
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("codex: %w", err)
	}
	ev.lines.Flush()
	usage := ev.usage(h.cfg.Models[p.cfg.Model].Pricing)
	sid := ev.threadID
	if sid == "" {
		sid = sessionID
	}
	h.report(req.Stdout, res.ExitCode, usage, sid)
	if ev.lines.Objects == 0 {
		if res.ExitCode == 0 {
			return harness.RunResult{}, errors.New("codex: the CLI printed no JSON events")
		}
		// The CLI failed before printing an event (bad flag, config...).
		return harness.RunResult{ExitCode: res.ExitCode, SessionID: sessionID, BudgetExceeded: errOut.BudgetRefusal()}, nil
	}
	exit := res.ExitCode
	if exit == 0 && ev.failed {
		exit = 1
	}
	out := harness.RunResult{ExitCode: exit, SessionID: sid, Usage: usage,
		BudgetExceeded: exit != 0 && (harness.BudgetRefusal(ev.failure) || errOut.BudgetRefusal())}
	if h.useSchema(p) && exit == 0 {
		out.Outputs = ev.outputs(req.Stdout)
	}
	return out, nil
}

// notes writes what the run log should know about the settings.
func (h *Harness) notes(w io.Writer, p prepared) {
	if w == nil {
		return
	}
	for _, n := range p.tools.notes {
		_, _ = fmt.Fprintln(w, n)
	}
	if p.cfg.MaxTurns > 0 {
		_, _ = fmt.Fprintf(w, "codex: Codex has no turn limit, so maxTurns %d is not enforced; the budget still applies\n", p.cfg.MaxTurns)
	}
	if p.cfg.OutputsSchema != nil && h.cfg.IgnoreOutputsSchema {
		_, _ = fmt.Fprintln(w, "codex: ignoreOutputsSchema is set; outputs come from .bloomery/outputs.json")
	}
}

// report writes one summary line to the task log; Codex's own events may
// hold file contents and are not copied.
func (h *Harness) report(w io.Writer, exit int, u harness.Usage, sid string) {
	if w == nil {
		return
	}
	if sid == "" {
		sid = "-"
	}
	_, _ = fmt.Fprintf(w, "codex: exit %d, %d input / %d output tokens, $%.4f, session %s\n",
		exit, u.InputTokens, u.OutputTokens, u.CostUSD, sid)
}
