// Package harnessmock is the builtin `mock` harness (DESIGN §15.2): a
// deterministic stand-in for an agent so e2e tests and the demo run
// without network or models.
//
// It follows a script. The script comes from the workspace file
// `.bloomery/mock.yaml` if present, else from the harness configuration.
// Each node key maps to a step:
//
//	nodes:
//	  implement:
//	    files:
//	      - {path: src/add.py, content: "def add(a, b):\n    return a + b\n"}
//	      - {path: old.txt, delete: true}
//	    commands: ["python3 -m unittest -q"]   # run inside the sandbox
//	    outputs: {summary: "added add()"}
//	    costUsd: 0.12
//	    sleep: 2s
//	    exitCode: 0
//	  build[1]: {...}  # a foreach child (item 1) before build itself
//	default: {...}   # used for nodes not listed
//
// Without a matching step it writes `bloomery-mock/<node>.md` holding the
// prompt. `{{prompt}}` and `{{node}}` in file content are replaced.
//
// It may only import pkg/.
package harnessmock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// Name is the harness's registered name.
const Name = "mock"

// Version is reported in Info and attestations.
const Version = "0.1.0"

// ScriptFile is the workspace file the harness reads first.
const ScriptFile = ".bloomery/mock.yaml"

func init() {
	harness.Builtins.Register(Name, func(_ context.Context, cfg plugin.Config, _ plugin.Host) (harness.Harness, error) {
		var c Config
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return New(c), nil
	})
}

// Config configures the harness.
type Config struct {
	Script *Script `json:"script,omitempty"`
}

// Script is the mock's behaviour per node.
type Script struct {
	Nodes   map[string]Step `json:"nodes,omitempty" yaml:"nodes"`
	Default *Step           `json:"default,omitempty" yaml:"default"`
}

// Step is what the mock does for one node.
type Step struct {
	Files    []FileChange   `json:"files,omitempty" yaml:"files"`
	Commands []string       `json:"commands,omitempty" yaml:"commands"`
	Outputs  map[string]any `json:"outputs,omitempty" yaml:"outputs"`
	CostUSD  float64        `json:"costUsd,omitempty" yaml:"costUsd"`
	Sleep    string         `json:"sleep,omitempty" yaml:"sleep"`
	ExitCode int            `json:"exitCode,omitempty" yaml:"exitCode"`
	// Fixes are applied by Resume: the first resume applies Fixes[0], and so
	// on. A resume past the last fix changes nothing.
	Fixes []Step `json:"fixes,omitempty" yaml:"fixes"`
}

// FileChange writes or deletes one workspace file.
type FileChange struct {
	Path    string `json:"path" yaml:"path"`
	Content string `json:"content,omitempty" yaml:"content"`
	Delete  bool   `json:"delete,omitempty" yaml:"delete"`
	Mode    uint32 `json:"mode,omitempty" yaml:"mode"`
}

// Harness is the mock harness.
type Harness struct{ cfg Config }

// New returns a mock harness.
func New(cfg Config) *Harness { return &Harness{cfg: cfg} }

// Info implements harness.Harness.
func (h *Harness) Info() harness.Info {
	return harness.Info{Name: Name, Version: Version, SupportsResume: true}
}

// Prepare implements harness.Harness. The mock needs no configuration in the
// sandbox.
func (h *Harness) Prepare(context.Context, sandbox.Sandbox, harness.Config) error { return nil }

func (h *Harness) script(ctx context.Context, sb sandbox.Sandbox) (*Script, error) {
	files, err := sb.GetFiles(ctx, []string{ScriptFile})
	switch {
	case err == nil:
		var s Script
		dec := yaml.NewDecoder(bytes.NewReader(files[0].Data))
		dec.KnownFields(true)
		if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("mock harness: %s: %w", ScriptFile, err)
		}
		return &s, nil
	case errors.Is(err, fs.ErrNotExist):
		return h.cfg.Script, nil
	default:
		return nil, fmt.Errorf("mock harness: read %s: %w", ScriptFile, err)
	}
}

func pick(s *Script, node string) (Step, bool) {
	if s == nil {
		return Step{}, false
	}
	if st, ok := s.Nodes[node]; ok {
		return st, true
	}
	// A foreach child runs as "<key>[<index>]": fall back to "<key>".
	if base, _, ok := strings.Cut(node, "["); ok {
		if st, ok := s.Nodes[base]; ok {
			return st, true
		}
	}
	if s.Default != nil {
		return *s.Default, true
	}
	return Step{}, false
}

// cleanPath keeps file changes inside the workspace.
func cleanPath(p string) (string, error) {
	c := path.Clean(p)
	if p == "" || path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, ".git/") || c == ".git" {
		return "", fmt.Errorf("mock harness: path %q must be relative to the workspace", p)
	}
	return c, nil
}

// sessionPrefix starts mock session ids: mock:<node>:<round>.
const sessionPrefix = "mock:"

func sessionID(node string, round int) string {
	return fmt.Sprintf("%s%s:%d", sessionPrefix, node, round)
}

func parseSession(id string) (string, int, error) {
	rest, ok := strings.CutPrefix(id, sessionPrefix)
	i := strings.LastIndex(rest, ":")
	if !ok || i < 0 {
		return "", 0, fmt.Errorf("mock harness: not a mock session id: %q", id)
	}
	round, err := strconv.Atoi(rest[i+1:])
	if err != nil {
		return "", 0, fmt.Errorf("mock harness: session id %q: %w", id, err)
	}
	return rest[:i], round, nil
}

// Run implements harness.Harness.
func (h *Harness) Run(ctx context.Context, sb sandbox.Sandbox, req harness.RunRequest) (harness.RunResult, error) {
	s, err := h.script(ctx, sb)
	if err != nil {
		return harness.RunResult{}, err
	}
	step, ok := pick(s, req.NodeKey)
	if !ok {
		step = Step{Files: []FileChange{{Path: "bloomery-mock/" + req.NodeKey + ".md", Content: "# {{node}}\n\n{{prompt}}\n"}}}
	}
	return h.apply(ctx, sb, step, req, 0)
}

// Resume implements harness.Harness: round k applies the node's Fixes[k-1].
func (h *Harness) Resume(ctx context.Context, sb sandbox.Sandbox, session string, req harness.RunRequest) (harness.RunResult, error) {
	node, round, err := parseSession(session)
	if err != nil {
		return harness.RunResult{}, err
	}
	s, err := h.script(ctx, sb)
	if err != nil {
		return harness.RunResult{}, err
	}
	req.NodeKey = node
	step := Step{}
	if base, ok := pick(s, node); ok && round < len(base.Fixes) {
		step = base.Fixes[round]
	}
	return h.apply(ctx, sb, step, req, round+1)
}

// apply performs one step: sleep, file changes, commands, outputs.
func (h *Harness) apply(ctx context.Context, sb sandbox.Sandbox, step Step, req harness.RunRequest, round int) (harness.RunResult, error) {
	if step.Sleep != "" {
		d, err := time.ParseDuration(step.Sleep)
		if err != nil {
			return harness.RunResult{}, fmt.Errorf("mock harness: sleep: %w", err)
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return harness.RunResult{}, fmt.Errorf("mock harness: %w", ctx.Err())
		}
	}
	repl := strings.NewReplacer("{{prompt}}", req.Prompt, "{{node}}", req.NodeKey, "{{round}}", strconv.Itoa(round))
	var written int64
	for _, f := range step.Files {
		p, err := cleanPath(f.Path)
		if err != nil {
			return harness.RunResult{}, err
		}
		if f.Delete {
			if _, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"rm", "-f", "--", p}}); err != nil {
				return harness.RunResult{}, fmt.Errorf("mock harness: delete %s: %w", p, err)
			}
			continue
		}
		data := repl.Replace(f.Content)
		written += int64(len(data))
		if err := sb.PutFiles(ctx, []sandbox.File{{Path: p, Data: []byte(data), Mode: fs.FileMode(f.Mode)}}); err != nil {
			return harness.RunResult{}, fmt.Errorf("mock harness: write %s: %w", p, err)
		}
	}
	exit := step.ExitCode
	for _, c := range step.Commands {
		res, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", c}, Env: req.Env, Stdout: req.Stdout, Stderr: req.Stderr})
		if err != nil {
			return harness.RunResult{}, fmt.Errorf("mock harness: %q: %w", c, err)
		}
		if res.ExitCode != 0 && exit == 0 {
			exit = res.ExitCode
		}
	}
	if len(step.Outputs) > 0 {
		raw, err := json.Marshal(step.Outputs)
		if err != nil {
			return harness.RunResult{}, fmt.Errorf("mock harness: outputs: %w", err)
		}
		if err := sb.PutFiles(ctx, []sandbox.File{{Path: harness.OutputsFile, Data: raw, Mode: 0o644}}); err != nil {
			return harness.RunResult{}, fmt.Errorf("mock harness: outputs: %w", err)
		}
	}
	if req.Stdout != nil {
		_, _ = fmt.Fprintf(req.Stdout, "mock harness: node %s, round %d, %d file change(s), exit %d\n", req.NodeKey, round, len(step.Files), exit)
	}
	return harness.RunResult{
		ExitCode:  exit,
		SessionID: sessionID(req.NodeKey, round),
		Usage: harness.Usage{
			InputTokens:  int64(len(req.Prompt)/4 + 1),
			OutputTokens: written/4 + 1,
			CostUSD:      step.CostUSD,
		},
		Outputs: step.Outputs,
	}, nil
}
