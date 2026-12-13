package harnesscli

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
)

// Profile is the plugin configuration (runner.yaml harnessConfig.<name>):
// how to call one agent CLI (ADR 0030).
type Profile struct {
	// Version identifies the profile in evidence; default "0".
	Version string `json:"version,omitempty"`
	// Command is the CLI inside the sandbox.
	Command []string `json:"command"`
	// Args and ResumeArgs are argument groups (see the package comment).
	Args       [][]string `json:"args,omitempty"`
	ResumeArgs [][]string `json:"resumeArgs,omitempty"`
	// ToolsSeparator joins ${allowedTools}; default ",".
	ToolsSeparator string `json:"toolsSeparator,omitempty"`
	// Env is added to every invocation; values may use variables.
	Env map[string]string `json:"env,omitempty"`
	// SkillsDir is where skills are unpacked, under the state directory.
	SkillsDir string `json:"skillsDir,omitempty"`
	// MCP is where and how MCP servers are written.
	MCP *MCPConfig `json:"mcp,omitempty"`
	// Files are written under the state directory before every run: path
	// (relative, like skillsDir) to content, taken as is (no variables).
	// They hold settings a CLI reads only from a file, such as the auth
	// mode it must use with a gateway.
	Files map[string]string `json:"files,omitempty"`
	// Output tells how to read the CLI's standard output.
	Output Output `json:"output"`
}

// MCPConfig names the MCP configuration file and its format.
type MCPConfig struct {
	File   string `json:"file"`
	Format string `json:"format"`
}

// Output describes the CLI's standard output.
type Output struct {
	// Format is json (one object, the last printed), jsonl (one event per
	// line) or text (nothing is read).
	Format string `json:"format"`
	// SessionID lists dotted paths tried in order.
	SessionID []string `json:"sessionID,omitempty"`
	// InputTokens, OutputTokens and CostUSD list paths that are added.
	InputTokens  []string `json:"inputTokens,omitempty"`
	OutputTokens []string `json:"outputTokens,omitempty"`
	CostUSD      []string `json:"costUSD,omitempty"`
	// Failure lists `path` (true or non-empty fails the run) or
	// `path=value` (equal fails the run) checks.
	Failure []string `json:"failure,omitempty"`
}

// Output formats.
const (
	formatJSON  = "json"
	formatJSONL = "jsonl"
	formatText  = "text"
)

// Variables a profile may use.
const (
	varModel        = "model"
	varMaxTurns     = "maxTurns"
	varAllowedTools = "allowedTools"
	varSystemPrompt = "systemPrompt"
	varPrompt       = "prompt"
	varSession      = "session"
	varGatewayURL   = "gatewayURL"
	varGatewayKey   = "gatewayKey"
	varStateDir     = "stateDir"
	varMCPConfig    = "mcpConfig"
	varSkillsDir    = "skillsDir"
)

var (
	knownVars = []string{varModel, varMaxTurns, varAllowedTools, varSystemPrompt, varPrompt, varSession,
		varGatewayURL, varGatewayKey, varStateDir, varMCPConfig, varSkillsDir}
	// pathVars expand to paths under the state directory; in env they must
	// begin the value and become absolute.
	pathVars = []string{varStateDir, varMCPConfig, varSkillsDir}
	// argOnlyVars must not reach the environment.
	argOnlyVars = []string{varPrompt, varSystemPrompt, varSession}
	varRef      = regexp.MustCompile(`\$\{([A-Za-z]+)\}`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// refs returns the variables s uses.
func refs(s string) []string {
	var out []string
	for _, m := range varRef.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// expand replaces variables; ok is false when one of them is empty.
func expand(s string, vars map[string]string) (string, bool) {
	ok := true
	out := varRef.ReplaceAllStringFunc(s, func(m string) string {
		v := vars[m[2:len(m)-1]]
		if v == "" {
			ok = false
		}
		return v
	})
	return out, ok
}

// uses reports whether any argument group uses the variable.
func uses(groups [][]string, name string) bool {
	for _, g := range groups {
		for _, a := range g {
			if slices.Contains(refs(a), name) {
				return true
			}
		}
	}
	return false
}

// validate checks the profile once, when the runner starts.
func (p *Profile) validate() error {
	var errs []error
	if len(p.Command) == 0 || p.Command[0] == "" {
		errs = append(errs, errors.New("command is required"))
	}
	for _, c := range p.Command {
		if len(refs(c)) > 0 {
			errs = append(errs, fmt.Errorf("command %q: variables are not allowed in the command", c))
		}
	}
	errs = append(errs, checkGroups("args", p.Args)...)
	errs = append(errs, checkGroups("resumeArgs", p.ResumeArgs)...)
	if uses(p.Args, varSession) {
		errs = append(errs, errors.New("args: ${session} belongs in resumeArgs"))
	}
	if len(p.ResumeArgs) > 0 && !uses(p.ResumeArgs, varSession) {
		errs = append(errs, errors.New("resumeArgs must use ${session}"))
	}
	// A restriction passed on Run must hold on Resume too.
	for _, v := range []string{varAllowedTools, varMCPConfig} {
		if len(p.ResumeArgs) > 0 && uses(p.Args, v) && !uses(p.ResumeArgs, v) {
			errs = append(errs, fmt.Errorf("resumeArgs must use ${%s} as args does", v))
		}
	}
	for k, v := range p.Env {
		errs = append(errs, checkEnv(k, v)...)
	}
	if p.SkillsDir != "" {
		if err := checkRelative(p.SkillsDir); err != nil {
			errs = append(errs, fmt.Errorf("skillsDir: %w", err))
		}
	}
	if p.MCP != nil {
		if err := checkRelative(p.MCP.File); err != nil {
			errs = append(errs, fmt.Errorf("mcp.file: %w", err))
		}
		if !slices.Contains(mcpFormats, p.MCP.Format) {
			errs = append(errs, fmt.Errorf("mcp.format %q: want one of %s", p.MCP.Format, strings.Join(mcpFormats, ", ")))
		}
	}
	errs = append(errs, p.checkFiles()...)
	errs = append(errs, p.Output.validate()...)
	if len(p.ResumeArgs) > 0 && len(p.Output.SessionID) == 0 {
		errs = append(errs, errors.New("resumeArgs needs output.sessionID to find the session"))
	}
	return errors.Join(errs...)
}

func checkGroups(field string, groups [][]string) []error {
	var errs []error
	for i, g := range groups {
		if len(g) == 0 {
			errs = append(errs, fmt.Errorf("%s[%d]: empty group", field, i))
		}
		for _, a := range g {
			for _, v := range refs(a) {
				switch {
				case !slices.Contains(knownVars, v):
					errs = append(errs, fmt.Errorf("%s[%d]: unknown variable ${%s}", field, i, v))
				case v == varGatewayKey:
					errs = append(errs, fmt.Errorf("%s[%d]: ${gatewayKey} is only allowed in env", field, i))
				}
			}
		}
	}
	return errs
}

func checkEnv(name, value string) []error {
	var errs []error
	if !envName.MatchString(name) || strings.HasPrefix(name, "BLOOMERY_") {
		errs = append(errs, fmt.Errorf("env %q: invalid name", name))
	}
	vs := refs(value)
	for _, v := range vs {
		switch {
		case !slices.Contains(knownVars, v):
			errs = append(errs, fmt.Errorf("env %s: unknown variable ${%s}", name, v))
		case slices.Contains(argOnlyVars, v):
			errs = append(errs, fmt.Errorf("env %s: ${%s} is only allowed in args", name, v))
		case slices.Contains(pathVars, v) && (len(vs) > 1 || !strings.HasPrefix(value, "${"+v+"}")):
			errs = append(errs, fmt.Errorf("env %s: ${%s} must begin the value and be its only variable", name, v))
		}
	}
	return errs
}

// checkFiles keeps files under the state directory, apart from the MCP
// file and the skills, and free of variables: a file never carries the
// gateway key.
func (p *Profile) checkFiles() []error {
	var errs []error
	for name, content := range p.Files {
		if err := checkRelative(name); err != nil {
			errs = append(errs, fmt.Errorf("files: %w", err))
			continue
		}
		c := path.Clean(name)
		if p.MCP != nil && c == path.Clean(p.MCP.File) {
			errs = append(errs, fmt.Errorf("files: %q is the mcp.file", name))
		}
		if p.SkillsDir != "" && (c == path.Clean(p.SkillsDir) || strings.HasPrefix(c, path.Clean(p.SkillsDir)+"/")) {
			errs = append(errs, fmt.Errorf("files: %q is inside skillsDir", name))
		}
		if len(refs(content)) > 0 {
			errs = append(errs, fmt.Errorf("files: %q: variables are not allowed in file contents", name))
		}
	}
	return errs
}

// checkRelative accepts a path that stays under the state directory.
func checkRelative(p string) error {
	c := path.Clean(p)
	if p == "" || path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return fmt.Errorf("%q must be a relative path under %s", p, harness.StateDir)
	}
	return nil
}

func (o *Output) validate() []error {
	var errs []error
	switch o.Format {
	case formatJSON, formatJSONL:
	case formatText:
		if len(o.SessionID)+len(o.InputTokens)+len(o.OutputTokens)+len(o.CostUSD)+len(o.Failure) > 0 {
			errs = append(errs, errors.New("output: text output has no fields to read"))
		}
	default:
		errs = append(errs, fmt.Errorf("output.format %q: want json, jsonl or text", o.Format))
	}
	for _, list := range [][]string{o.SessionID, o.InputTokens, o.OutputTokens, o.CostUSD, o.Failure} {
		for _, p := range list {
			key, _, _ := strings.Cut(p, "=")
			if key == "" || strings.Contains(key, "..") || strings.HasPrefix(key, ".") || strings.HasSuffix(key, ".") {
				errs = append(errs, fmt.Errorf("output: invalid path %q", p))
			}
		}
	}
	return errs
}
