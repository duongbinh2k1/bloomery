// Package harnessclaudecode is the builtin `claude-code` harness (DESIGN
// §15.2): it runs the Claude Code CLI in print mode with JSON output inside
// the sandbox and resumes sessions by id. It may only import pkg/.
//
// Flags used (checked against Claude Code 2.1): -p, --output-format json,
// --resume, --model, --max-turns, --allowedTools, --permission-mode,
// --append-system-prompt, --mcp-config, --strict-mcp-config, and --version
// when Prepare probes for AGENTS.md support (ADR 0055). The prompt goes on
// stdin, never on the command line.
package harnessclaudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the harness's registry name.
const Name = "claude-code"

// Version is the plugin version.
const Version = "0.1.0"

const (
	// configDir is CLAUDE_CONFIG_DIR inside the workspace: user-level skills
	// and session transcripts live there, so a resume in the same sandbox
	// finds the session, and nothing of it is committed.
	configDir = harness.StateDir + "/claude"
	mcpFile   = harness.StateDir + "/mcp.json"
	// maxOutput caps the JSON result read from stdout.
	maxOutput = 4 << 20
	// preparedTTL bounds how long an unused Prepare is remembered.
	preparedTTL = 48 * time.Hour
)

// Config is the plugin configuration (runner.yaml harnessConfig.claude-code).
type Config struct {
	// Command is the CLI inside the sandbox; default ["claude"].
	Command []string `json:"command,omitempty"`
	// PermissionMode is passed as --permission-mode; default "dontAsk"
	// (tools outside allowedTools are denied without prompting).
	PermissionMode string `json:"permissionMode,omitempty"`
	// Env is added to every CLI invocation (no secrets: use the gateway key).
	Env map[string]string `json:"env,omitempty"`
}

func init() {
	harness.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (harness.Harness, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c), nil
	})
}

// Harness is the Claude Code harness. One instance serves many sandboxes;
// what Prepare received is kept per sandbox id, in memory only, so the
// gateway key is never written into the workspace.
type Harness struct {
	cfg Config

	mu       sync.Mutex
	prepared map[string]prepared
}

type prepared struct {
	cfg     harness.Config
	withMCP bool
	// agentsNote is printed to the run log on every invocation (ADR 0055).
	agentsNote string
	at         time.Time
}

// New returns the harness.
func New(cfg Config) *Harness {
	if len(cfg.Command) == 0 {
		cfg.Command = []string{"claude"}
	}
	if cfg.PermissionMode == "" {
		cfg.PermissionMode = "dontAsk"
	}
	return &Harness{cfg: cfg, prepared: map[string]prepared{}}
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Version: Version, SupportsResume: true, SupportsMCP: true, SupportsSkills: true}
}

// Prepare writes skills, the MCP configuration and the user-level CLAUDE.md
// into the harness state directory and remembers the run settings for this
// sandbox. The CLAUDE.md imports the repository's AGENTS.md only for a CLI
// too old to read it itself (ADR 0055).
func (h *Harness) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	var files []sandbox.File
	for _, sk := range cfg.Skills {
		if !safeName(sk.Name) {
			return fmt.Errorf("claude-code: invalid skill name %q", sk.Name)
		}
		for _, f := range sk.Files {
			p := path.Clean(f.Path)
			if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
				return fmt.Errorf("claude-code: skill %s: file %q escapes the skill directory", sk.Name, f.Path)
			}
			files = append(files, sandbox.File{Path: path.Join(configDir, "skills", sk.Name, p), Mode: f.Mode, Data: f.Data})
		}
	}
	if len(cfg.MCPServers) > 0 {
		raw, err := mcpConfig(cfg.MCPServers)
		if err != nil {
			return err
		}
		files = append(files, sandbox.File{Path: mcpFile, Mode: 0o600, Data: raw})
	}
	agents, err := h.planAgentsMD(ctx, sb, h.env(prepared{}, harness.RunRequest{}))
	if err != nil {
		return err
	}
	// Always written: it keeps CLAUDE_CONFIG_DIR present, and a second
	// Prepare in the same workspace replaces an import the first one wrote.
	files = append(files, sandbox.File{Path: memoryFile, Mode: 0o644, Data: []byte(agents.memory)})
	if err := sb.PutFiles(ctx, files); err != nil {
		return fmt.Errorf("claude-code: prepare: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for id, p := range h.prepared {
		if now.Sub(p.at) > preparedTTL {
			delete(h.prepared, id)
		}
	}
	h.prepared[sb.ID()] = prepared{cfg: cfg, withMCP: len(cfg.MCPServers) > 0, agentsNote: agents.note, at: now}
	return nil
}

func safeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !nameRune(r) {
			return false
		}
	}
	return true
}

func nameRune(r rune) bool {
	return r == '-' || r == '_' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

// mcpConfig renders the --mcp-config file.
func mcpConfig(servers []harness.MCPServer) ([]byte, error) {
	out := map[string]any{}
	for _, s := range servers {
		if !safeName(s.Name) {
			return nil, fmt.Errorf("claude-code: invalid MCP server name %q", s.Name)
		}
		switch {
		case s.URL != "":
			out[s.Name] = map[string]any{"type": "http", "url": s.URL}
		case len(s.Command) > 0:
			e := map[string]any{"command": s.Command[0], "args": s.Command[1:]}
			if len(s.Env) > 0 {
				e["env"] = s.Env
			}
			out[s.Name] = e
		default:
			return nil, fmt.Errorf("claude-code: MCP server %s has neither a command nor a URL", s.Name)
		}
	}
	return json.MarshalIndent(map[string]any{"mcpServers": out}, "", "  ")
}

// Run implements harness.Harness.
func (h *Harness) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	return h.invoke(ctx, sb, "", req)
}

// Resume implements harness.Harness.
func (h *Harness) Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	if sessionID == "" {
		return harness.RunResult{}, errors.New("claude-code: resume needs a session id")
	}
	return h.invoke(ctx, sb, sessionID, req)
}

// args builds the CLI arguments (after the command itself).
func (h *Harness) args(p prepared, sessionID, systemPrompt string) []string {
	args := []string{"-p", "--output-format", "json", "--permission-mode", h.cfg.PermissionMode, "--strict-mcp-config"}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	if p.cfg.Model != "" {
		args = append(args, "--model", p.cfg.Model)
	}
	if p.cfg.MaxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(p.cfg.MaxTurns))
	}
	if len(p.cfg.AllowedTools) > 0 {
		args = append(args, "--allowedTools", strings.Join(p.cfg.AllowedTools, ","))
	}
	if systemPrompt != "" {
		args = append(args, "--append-system-prompt", systemPrompt)
	}
	if p.withMCP {
		args = append(args, "--mcp-config", mcpFile)
	}
	return args
}

// env is the CLI environment: plugin env, gateway routing, request env.
func (h *Harness) env(p prepared, req harness.RunRequest) map[string]string {
	env := map[string]string{
		"DISABLE_AUTOUPDATER":                      "1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
	}
	for k, v := range h.cfg.Env {
		env[k] = v
	}
	if p.cfg.GatewayURL != "" {
		env["ANTHROPIC_BASE_URL"] = p.cfg.GatewayURL
	}
	if p.cfg.VirtualKey != "" {
		env["ANTHROPIC_API_KEY"] = p.cfg.VirtualKey
	}
	for k, v := range req.Env {
		env[k] = v
	}
	return env
}

// result is the part of the CLI's JSON output the harness reads.
type result struct {
	Type      string  `json:"type"`
	Subtype   string  `json:"subtype"`
	IsError   bool    `json:"is_error"`
	Result    string  `json:"result"`
	SessionID string  `json:"session_id"`
	CostUSD   float64 `json:"total_cost_usd"`
	NumTurns  int     `json:"num_turns"`
	Usage     struct {
		InputTokens         int64 `json:"input_tokens"`
		CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadTokens     int64 `json:"cache_read_input_tokens"`
		OutputTokens        int64 `json:"output_tokens"`
	} `json:"usage"`
}

func (h *Harness) invoke(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	h.mu.Lock()
	p, ok := h.prepared[sb.ID()]
	h.mu.Unlock()
	if !ok {
		return harness.RunResult{}, errors.New("claude-code: Prepare was not called for this sandbox")
	}
	// CLAUDE_CONFIG_DIR must be absolute; the shell resolves it against the
	// workspace without the harness knowing host or container paths.
	cmd := append([]string{"sh", "-c", `CLAUDE_CONFIG_DIR="$PWD/` + configDir + `" exec "$0" "$@"`}, h.cfg.Command...)
	cmd = append(cmd, h.args(p, sessionID, req.SystemPrompt)...)
	if req.Stdout != nil && p.agentsNote != "" {
		_, _ = fmt.Fprintln(req.Stdout, p.agentsNote)
	}
	var stdout limitedBuffer
	stdout.max = maxOutput
	errOut := io.Discard
	if req.Stderr != nil {
		errOut = req.Stderr
	}
	res, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: cmd, Env: h.env(p, req), Stdin: strings.NewReader(req.Prompt), Stdout: &stdout, Stderr: errOut,
	})
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("claude-code: %w", err)
	}
	out, perr := parse(stdout.Bytes())
	if req.Stdout != nil {
		_, _ = fmt.Fprintf(req.Stdout, "claude-code: exit %d, %s, %d turn(s), $%.4f, session %s\n",
			res.ExitCode, orDash(out.Subtype), out.NumTurns, out.CostUSD, orDash(out.SessionID))
	}
	if perr != nil {
		if res.ExitCode == 0 {
			return harness.RunResult{}, perr
		}
		// The CLI failed before printing a result (bad flag, no auth...).
		return harness.RunResult{ExitCode: res.ExitCode, SessionID: sessionID}, nil
	}
	exit := res.ExitCode
	if exit == 0 && (out.IsError || (out.Subtype != "" && out.Subtype != "success")) {
		exit = 1
	}
	sid := out.SessionID
	if sid == "" {
		sid = sessionID
	}
	return harness.RunResult{
		ExitCode:       exit,
		SessionID:      sid,
		BudgetExceeded: exit != 0 && harness.BudgetRefusal(out.Result),
		Usage: harness.Usage{
			InputTokens:  out.Usage.InputTokens + out.Usage.CacheCreationTokens + out.Usage.CacheReadTokens,
			OutputTokens: out.Usage.OutputTokens,
			CostUSD:      out.CostUSD,
		},
	}, nil
}

// parse reads the result object; the CLI prints exactly one JSON object
// with --output-format json, but tolerate leading noise lines.
func parse(b []byte) (result, error) {
	b = bytes.TrimSpace(b)
	if i := bytes.LastIndex(b, []byte("\n{")); i >= 0 && !json.Valid(b) {
		b = b[i+1:]
	}
	var r result
	if len(b) == 0 {
		return r, errors.New("claude-code: the CLI printed no result")
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("claude-code: unexpected output (not the JSON result): %w", err)
	}
	if r.Type != "" && r.Type != "result" {
		return r, fmt.Errorf("claude-code: unexpected output type %q", r.Type)
	}
	return r, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// limitedBuffer keeps at most max bytes.
type limitedBuffer struct {
	max int
	buf bytes.Buffer
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) Bytes() []byte { return l.buf.Bytes() }
