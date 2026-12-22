// Package harness defines the agent Harness plugin interface (DESIGN §15).
package harness

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// OutputsFile is where an agent writes structured outputs, relative to the
// workspace (DESIGN §15.3).
const OutputsFile = ".bloomery/outputs.json"

// Info describes a harness.
type Info struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	SupportsResume bool   `json:"supportsResume"`
	SupportsMCP    bool   `json:"supportsMCP"`
	SupportsSkills bool   `json:"supportsSkills"`
}

// Skill is a skill bundle to unpack where the harness reads skills.
type Skill struct {
	Name   string
	Digest string
	Files  []sandbox.File
}

// MCPServer is an MCP server the agent may use.
type MCPServer struct {
	Name    string
	Command []string
	URL     string
	Env     map[string]string
}

// Config is what Prepare writes into the sandbox before a run.
type Config struct {
	Model        string
	MaxTurns     int
	AllowedTools []string
	Skills       []Skill
	MCPServers   []MCPServer
	// GatewayURL and VirtualKey route model calls through the gateway
	// (DESIGN §16); empty for harnesses that call no model.
	GatewayURL string
	VirtualKey string
	// OutputsSchema is the node's outputsSchema (DESIGN §15.3), nil when it
	// declares none. A harness whose CLI can hold the agent's final answer
	// to a JSON Schema uses it and returns that answer as RunResult.Outputs;
	// the others ignore it: the runner shows it to every agent in
	// RunRequest.SystemPrompt and checks the outputs itself.
	OutputsSchema map[string]any
}

// RunRequest is one agent run.
type RunRequest struct {
	Prompt       string
	SystemPrompt string
	// TaskID and NodeKey identify the work; harnesses may use them to pick
	// behaviour (the mock harness does) but must not depend on their format.
	TaskID  string
	NodeKey string
	Env     map[string]string
	Stdout  io.Writer
	Stderr  io.Writer
}

// Usage is what the harness reports about model usage.
type Usage struct {
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
}

// RunResult is the outcome of a run. A non-zero ExitCode is a failed run,
// not an error; errors are for runs that could not happen at all.
type RunResult struct {
	ExitCode      int
	SessionID     string
	Usage         Usage
	Outputs       map[string]any
	TranscriptRef string
	// BudgetExceeded reports a failed run that stopped because the model
	// gateway refused a call: the task's budget is spent (ADR 0073). The
	// node then waits for its owner to raise the budget instead of failing.
	BudgetExceeded bool
}

// BudgetRefusal reports whether text, an agent CLI's error output, carries
// the model gateway's refusal of a spent key. LiteLLM refuses with error
// type budget_exceeded and the message "Budget has been exceeded!".
func BudgetRefusal(text string) bool {
	t := strings.ToLower(text)
	return strings.Contains(t, "budget_exceeded") || strings.Contains(t, "budget has been exceeded")
}

// Harness runs an agent inside a sandbox.
type Harness interface {
	Info() Info
	Prepare(ctx context.Context, sb sandbox.Sandbox, cfg Config) error
	Run(ctx context.Context, sb sandbox.Sandbox, req RunRequest) (RunResult, error)
	// Resume continues a session with req.Prompt as the next message (the
	// verification loop sends the failure summary, DESIGN §17.1). Env and the
	// output writers apply as in Run. It returns ErrResumeNotSupported unless
	// Info().SupportsResume.
	Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req RunRequest) (RunResult, error)
}

// StateDir is the workspace directory where a harness keeps its own files
// (configuration, skills, session state). The runner never commits it.
const StateDir = ".bloomery/harness"

// ErrResumeNotSupported is returned by harnesses without session resume.
var ErrResumeNotSupported = errors.New("harness: resume not supported")

// Builtins is the registry of builtin harnesses.
var Builtins = plugin.NewRegistry[Harness]("harness")
