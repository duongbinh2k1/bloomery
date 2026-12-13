// Package harnesscli is the builtin `cli` harness (DESIGN §15.2, ADR 0030):
// it runs any agent CLI with a headless mode, described by a profile in
// the runner configuration instead of code. It may only import pkg/.
//
// A profile gives the command, argument groups, environment, where skills
// and MCP configuration go, fixed files the CLI reads its settings from,
// and how to read the output. Variables
// (${model}, ${maxTurns}, ${allowedTools}, ${systemPrompt}, ${prompt},
// ${session}, ${gatewayURL}, ${gatewayKey}, ${stateDir}, ${mcpConfig},
// ${skillsDir}) are filled per run. An argument group that uses an empty
// variable is left out, and so is an env entry that ends up empty.
//
// The prompt goes on stdin unless a group uses ${prompt}. The system prompt
// is put before the prompt unless a group uses ${systemPrompt}. A JobSpec
// that sets allowed tools, skills or MCP servers the profile cannot pass is
// refused rather than run without them.
package harnesscli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the harness's registry name.
const Name = "cli"

// preparedTTL bounds how long an unused Prepare is remembered.
const preparedTTL = 48 * time.Hour

// absScript makes the env entries named in BLOOMERY_ABS_ENV absolute
// against the workspace, then runs the CLI. Names are checked against
// [A-Za-z_][A-Za-z0-9_]* when the profile is loaded, so eval is safe.
const absScript = `for v in $BLOOMERY_ABS_ENV; do eval "export $v=\"\$PWD/\${$v}\""; done; unset BLOOMERY_ABS_ENV; exec "$0" "$@"`

func init() {
	harness.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (harness.Harness, error) {
		var p Profile
		if err := cfg.Decode(&p); err != nil {
			return nil, err
		}
		return New(p)
	})
}

// Harness runs one profile. One instance serves many sandboxes; what
// Prepare received is kept per sandbox id, in memory only, so the gateway
// key is never written into the workspace.
type Harness struct {
	p Profile

	mu       sync.Mutex
	prepared map[string]prepared
}

type prepared struct {
	cfg       harness.Config
	mcpFile   string
	skillsDir string
	at        time.Time
}

// New checks the profile and returns the harness.
func New(p Profile) (*Harness, error) {
	if p.Version == "" {
		p.Version = "0"
	}
	if p.ToolsSeparator == "" {
		p.ToolsSeparator = ","
	}
	if err := p.validate(); err != nil {
		return nil, fmt.Errorf("cli harness profile: %w", err)
	}
	return &Harness{p: p, prepared: map[string]prepared{}}, nil
}

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{
		Name: Name, Version: h.p.Version,
		SupportsResume: len(h.p.ResumeArgs) > 0,
		SupportsMCP:    h.p.MCP != nil,
		SupportsSkills: h.p.SkillsDir != "",
	}
}

// Prepare writes skills and MCP configuration under the state directory
// and remembers the run settings for this sandbox.
func (h *Harness) Prepare(ctx context.Context, sb sandbox.Sandbox, cfg harness.Config) error {
	if err := h.supports(cfg); err != nil {
		return err
	}
	p := prepared{cfg: cfg, at: time.Now()}
	files := []sandbox.File{{Path: harness.StateDir + "/.keep", Mode: 0o644}}
	for _, name := range slices.Sorted(maps.Keys(h.p.Files)) {
		files = append(files, sandbox.File{Path: path.Join(harness.StateDir, name), Mode: 0o644, Data: []byte(h.p.Files[name])})
	}
	if len(cfg.Skills) > 0 {
		p.skillsDir = path.Join(harness.StateDir, h.p.SkillsDir)
		sf, err := skillFiles(p.skillsDir, cfg.Skills)
		if err != nil {
			return err
		}
		files = append(files, sf...)
	}
	if len(cfg.MCPServers) > 0 {
		raw, err := renderMCP(h.p.MCP.Format, cfg.MCPServers)
		if err != nil {
			return fmt.Errorf("cli: %w", err)
		}
		p.mcpFile = path.Join(harness.StateDir, h.p.MCP.File)
		files = append(files, sandbox.File{Path: p.mcpFile, Mode: 0o600, Data: raw})
	}
	if err := sb.PutFiles(ctx, files); err != nil {
		return fmt.Errorf("cli: prepare: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, old := range h.prepared {
		if p.at.Sub(old.at) > preparedTTL {
			delete(h.prepared, id)
		}
	}
	h.prepared[sb.ID()] = p
	return nil
}

// supports refuses settings the profile cannot pass to the CLI.
func (h *Harness) supports(cfg harness.Config) error {
	var missing []string
	if len(cfg.AllowedTools) > 0 && !uses(h.p.Args, varAllowedTools) {
		missing = append(missing, "allowed tools (no ${allowedTools} in args)")
	}
	if len(cfg.Skills) > 0 && h.p.SkillsDir == "" {
		missing = append(missing, "skills (no skillsDir)")
	}
	if len(cfg.MCPServers) > 0 && h.p.MCP == nil {
		missing = append(missing, "MCP servers (no mcp)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("cli: this profile cannot pass %s to the agent", strings.Join(missing, ", "))
	}
	return nil
}

func skillFiles(dir string, skills []harness.Skill) ([]sandbox.File, error) {
	var files []sandbox.File
	for _, sk := range skills {
		if !safeName(sk.Name) {
			return nil, fmt.Errorf("cli: invalid skill name %q", sk.Name)
		}
		for _, f := range sk.Files {
			p := path.Clean(f.Path)
			if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
				return nil, fmt.Errorf("cli: skill %s: file %q escapes the skill directory", sk.Name, f.Path)
			}
			files = append(files, sandbox.File{Path: path.Join(dir, sk.Name, p), Mode: f.Mode, Data: f.Data})
		}
	}
	return files, nil
}

// Run implements harness.Harness.
func (h *Harness) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	return h.invoke(ctx, sb, "", req)
}

// Resume implements harness.Harness.
func (h *Harness) Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	if len(h.p.ResumeArgs) == 0 {
		return harness.RunResult{}, harness.ErrResumeNotSupported
	}
	if sessionID == "" {
		return harness.RunResult{}, errors.New("cli: resume needs a session id")
	}
	return h.invoke(ctx, sb, sessionID, req)
}

// vars are the variable values for one invocation.
func (h *Harness) vars(p prepared, sessionID string, req harness.RunRequest) map[string]string {
	v := map[string]string{
		varModel:        p.cfg.Model,
		varAllowedTools: strings.Join(p.cfg.AllowedTools, h.p.ToolsSeparator),
		varSystemPrompt: req.SystemPrompt,
		varSession:      sessionID,
		varGatewayURL:   p.cfg.GatewayURL,
		varGatewayKey:   p.cfg.VirtualKey,
		varStateDir:     harness.StateDir,
		varMCPConfig:    p.mcpFile,
		varSkillsDir:    p.skillsDir,
	}
	if p.cfg.MaxTurns > 0 {
		v[varMaxTurns] = strconv.Itoa(p.cfg.MaxTurns)
	}
	return v
}

// args expands the argument groups, leaving out those with an empty
// variable.
func args(groups [][]string, vars map[string]string) []string {
	var out []string
	for _, g := range groups {
		exp := make([]string, 0, len(g))
		keep := true
		for _, a := range g {
			s, ok := expand(a, vars)
			if !ok {
				keep = false
				break
			}
			exp = append(exp, s)
		}
		if keep {
			out = append(out, exp...)
		}
	}
	return out
}

// env builds the CLI environment and the names the shell makes absolute.
func (h *Harness) env(vars map[string]string, req harness.RunRequest) (map[string]string, []string) {
	env := map[string]string{}
	var abs []string
	for k, raw := range h.p.Env {
		val, ok := expand(raw, vars)
		if !ok || val == "" {
			continue
		}
		for _, pv := range pathVars {
			if strings.HasPrefix(raw, "${"+pv+"}") {
				abs = append(abs, k)
			}
		}
		env[k] = val
	}
	for k, v := range req.Env {
		env[k] = v
	}
	return env, abs
}

// prompt is the prompt with the system prompt before it, unless an
// argument carries the system prompt: most CLIs have no flag for it.
func prompt(groups [][]string, req harness.RunRequest) string {
	if req.SystemPrompt != "" && !uses(groups, varSystemPrompt) {
		return req.SystemPrompt + "\n\n" + req.Prompt
	}
	return req.Prompt
}

func (h *Harness) invoke(ctx context.Context, sb sandbox.Sandbox, sessionID string, req harness.RunRequest) (harness.RunResult, error) {
	h.mu.Lock()
	p, ok := h.prepared[sb.ID()]
	h.mu.Unlock()
	if !ok {
		return harness.RunResult{}, errors.New("cli: Prepare was not called for this sandbox")
	}
	groups := h.p.Args
	if sessionID != "" {
		groups = h.p.ResumeArgs
	}
	vars := h.vars(p, sessionID, req)
	vars[varPrompt] = prompt(groups, req)
	stdin := vars[varPrompt]
	if uses(groups, varPrompt) {
		stdin = ""
	}
	env, abs := h.env(vars, req)
	cmd := append(append([]string{}, h.p.Command...), args(groups, vars)...)
	if len(abs) > 0 {
		env["BLOOMERY_ABS_ENV"] = strings.Join(abs, " ")
		cmd = append([]string{"sh", "-c", absScript}, cmd...)
	}
	col := &collector{out: h.p.Output}
	errOut := io.Discard
	if req.Stderr != nil {
		errOut = req.Stderr
	}
	res, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: cmd, Env: env, Stdin: strings.NewReader(stdin), Stdout: col, Stderr: errOut,
	})
	if err != nil {
		return harness.RunResult{}, fmt.Errorf("cli: %w", err)
	}
	out, perr := col.result()
	h.report(req.Stdout, p, res.ExitCode, out)
	if h.p.Output.Format != formatText && (perr != nil || out.objects == 0) {
		if res.ExitCode == 0 {
			if perr == nil {
				perr = errors.New("the CLI printed no JSON events")
			}
			return harness.RunResult{}, fmt.Errorf("cli: %w", perr)
		}
		// The CLI failed before printing a result (bad flag, no auth...).
		return harness.RunResult{ExitCode: res.ExitCode, SessionID: sessionID}, nil
	}
	exit := res.ExitCode
	if exit == 0 && out.failed {
		exit = 1
	}
	sid := out.sessionID
	if sid == "" {
		sid = sessionID
	}
	return harness.RunResult{ExitCode: exit, SessionID: sid, Usage: out.usage}, nil
}

// report writes one summary line to the task log; the CLI's own output may
// hold file contents and is not copied.
func (h *Harness) report(w io.Writer, p prepared, exit int, out parsed) {
	if w == nil {
		return
	}
	agent := path.Base(h.p.Command[0])
	if p.cfg.MaxTurns > 0 && !uses(h.p.Args, varMaxTurns) {
		_, _ = fmt.Fprintf(w, "%s: maxTurns %d is not passed by this profile; the budget still applies\n", agent, p.cfg.MaxTurns)
	}
	sid := out.sessionID
	if sid == "" {
		sid = "-"
	}
	_, _ = fmt.Fprintf(w, "%s: exit %d, %d input / %d output tokens, $%.4f, session %s\n",
		agent, exit, out.usage.InputTokens, out.usage.OutputTokens, out.usage.CostUSD, sid)
}
