package evidence

import (
	"encoding/json"
	"fmt"
	"time"
)

// StatementType is the in-toto Statement v1 type.
const StatementType = "https://in-toto.io/Statement/v1"

// Predicate types (DESIGN §19.2).
const (
	TaskPredicateType = "https://bloomery.dev/attestation/task/v0.1"
	NodePredicateType = "https://bloomery.dev/attestation/node/v0.1"
	RunPredicateType  = "https://bloomery.dev/attestation/run/v0.1"
)

// Subject names. Digests are lowercase hex keyed by algorithm.
const (
	SubjectCommit   = "git+commit" // digest {"gitCommit": sha}
	SubjectArtifact = "artifact:"  // + name; digest {"sha256": ...}
	SubjectTask     = "attestation:task/"
	SubjectNode     = "attestation:node/"
	SubjectMR       = "merge-request:" // + provider ref; digest {"gitCommit": head}
)

// Statement is an in-toto Statement v1.
type Statement struct {
	Type          string          `json:"_type"`
	Subject       []Subject       `json:"subject"`
	PredicateType string          `json:"predicateType"`
	Predicate     json.RawMessage `json:"predicate"`
}

// Subject is one thing a statement is about.
type Subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// NewStatement builds a statement with predicate p encoded as JSON.
func NewStatement(predicateType string, subjects []Subject, p any) (Statement, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return Statement{}, fmt.Errorf("encode predicate: %w", err)
	}
	if subjects == nil {
		subjects = []Subject{}
	}
	return Statement{Type: StatementType, Subject: subjects, PredicateType: predicateType, Predicate: raw}, nil
}

// ParseStatement decodes an envelope's payload as a statement.
func ParseStatement(e Envelope) (Statement, error) {
	if e.PayloadType != PayloadType {
		return Statement{}, fmt.Errorf("payload type %q, want %q", e.PayloadType, PayloadType)
	}
	var st Statement
	if err := json.Unmarshal(e.Payload, &st); err != nil {
		return Statement{}, fmt.Errorf("decode statement: %w", err)
	}
	if st.Type != StatementType {
		return Statement{}, fmt.Errorf("statement type %q, want %q", st.Type, StatementType)
	}
	return st, nil
}

// NodeID is how a node visit is named in subjects and bundle locators:
// "<nodeKey>#<visit>" (a node key can run more than once in a run).
func NodeID(nodeKey string, visit int) string { return fmt.Sprintf("%s#%d", nodeKey, visit) }

// NodeIDOf is NodeID with "[index]" for a foreach child, which shares its
// foreach's key and visit.
func NodeIDOf(nodeKey string, visit int, itemIndex *int) string {
	if itemIndex == nil {
		return NodeID(nodeKey, visit)
	}
	return fmt.Sprintf("%s#%d[%d]", nodeKey, visit, *itemIndex)
}

// TaskPredicate is signed by the runner that ran the task.
type TaskPredicate struct {
	RunID         string `json:"runId"`
	NodeKey       string `json:"nodeKey"`
	TaskID        string `json:"taskId"`
	JobSpecDigest string `json:"jobspecDigest"` // hex sha256
	RunnerID      string `json:"runnerId"`
	Isolation     string `json:"isolation"`
	Harness       string `json:"harness,omitempty"`
	HarnessVer    string `json:"harnessVersion,omitempty"`
	Model         string `json:"model,omitempty"`
	// ModelProviders are the providers the model gateway routes Model to,
	// as it reported them when the task was leased (ADR 0049).
	ModelProviders []string `json:"modelProviders,omitempty"`
	// Skills are the skill bundles installed for the agent (ADR 0025).
	Skills []SkillRef `json:"skills,omitempty"`
	// Knowledge lists the documents whose passages the runner gave the
	// agent (ADR 0026).
	Knowledge []KnowledgeRef `json:"knowledge,omitempty"`
	// McpServers are the MCP servers the agent was given, by spec digest
	// (ADR 0049).
	McpServers []McpServerRef `json:"mcpServers,omitempty"`
	// MCP counts the agent's tool calls through the runner's MCP gateway.
	MCP        []MCPCalls     `json:"mcp,omitempty"`
	Attempts   int            `json:"attempts"`
	Succeeded  bool           `json:"succeeded"`
	ErrorCode  string         `json:"errorCode,omitempty"`
	Verify     *VerifySummary `json:"verifyReport,omitempty"`
	Usage      Usage          `json:"usage"`
	StartedAt  time.Time      `json:"startedAt"`
	FinishedAt time.Time      `json:"finishedAt"`
	// ProtectedPaths is "passed", "failed", "review" (changes awaiting
	// approval, ADR 0040) or "" when none were configured.
	ProtectedPaths string `json:"protectedPathsCheck,omitempty"`
	// ProtectedChanges are the protected paths the change touches under
	// review (ADR 0040).
	ProtectedChanges []string `json:"protectedChanges,omitempty"`
	// SecretScan is "passed" or "failed" when the runner scanned the
	// change for secrets before pushing it, "" when it did not get that
	// far (ADR 0032).
	SecretScan string `json:"secretScan,omitempty"`
	// BaseSecretScan is the scan of the checkout before the agent
	// started (ADR 0054); nil when it did not run.
	BaseSecretScan *BaseSecretScan `json:"baseSecretScan,omitempty"`
	// Holdouts are the packs' holdout checks run on the task's commit
	// (ADR 0058).
	Holdouts []HoldoutResult `json:"holdouts,omitempty"`
	// Changes are the files the task's commits changed, listed by the
	// runner with git outside the sandbox (ADR 0046).
	Changes *Changes `json:"changes,omitempty"`
	// ConflictsResolved are the merges an agent resolved in an integrate
	// task (ADR 0047).
	ConflictsResolved []ResolvedConflict `json:"conflictsResolved,omitempty"`
}

// ResolvedConflict is one merge whose conflicts an agent resolved.
type ResolvedConflict struct {
	Branch string   `json:"branch"`
	Files  []string `json:"files"`
}

// MaxChangedFiles is how many paths Changes lists; past it the list is
// truncated and FileCount keeps the total (ADR 0046).
const MaxChangedFiles = 2000

// Changes is what a task's commits changed against the commit it started
// from.
type Changes struct {
	// Files are the changed paths, sorted, at most MaxChangedFiles.
	Files     []string `json:"files"`
	FileCount int      `json:"fileCount"`
	// Added and Deleted count lines; binary files count none.
	Added     int64 `json:"added"`
	Deleted   int64 `json:"deleted"`
	Truncated bool  `json:"truncated"`
}

// SkillRef names an installed skill bundle by digest ("sha256:<hex>").
type SkillRef struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	// Source is where the server fetched the bundle from (git+<url>@<commit>//<path>
	// or oci://<ref>), empty for a pushed bundle (ADR 0076).
	Source string `json:"source,omitempty"`
}

// McpServerRef names an MCP server by the digest of its spec
// ("sha256:<hex>", resource.McpServerSpec.Digest).
type McpServerRef struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
	// Source is the pinned image of an image server or the URL of an http
	// server (ADR 0076).
	Source string `json:"source,omitempty"`
}

// KnowledgeRef is a document of a knowledge source at the version read.
type KnowledgeRef struct {
	Source   string `json:"source"`
	Scope    string `json:"scope"`
	Document string `json:"document"`
	Version  string `json:"version"`
	// Digest is "sha256:<hex>" of the document text as indexed.
	Digest string `json:"digest"`
}

// MCPCalls counts calls to one tool of one MCP server.
type MCPCalls struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Calls  int    `json:"calls"`
	Errors int    `json:"errors"`
}

// HoldoutResult is one pack's holdout checks (ADR 0058): whether they
// passed on the task's commit, never their output.
type HoldoutResult struct {
	Pack       string `json:"pack"`
	Digest     string `json:"digest"`
	Passed     bool   `json:"passed"`
	DurationMs int64  `json:"durationMs"`
}

// VerifySummary summarizes the verify report artifact.
type VerifySummary struct {
	Digest    string `json:"digest"` // hex sha256 of verify-report.json
	Passed    bool   `json:"passed"`
	FixRounds int    `json:"fixRounds"`
	// FreshSandbox: the checks ran on the task's commit in a sandbox the
	// agent never used (ADR 0051).
	FreshSandbox bool `json:"freshSandbox,omitempty"`
}

// Usage is model usage.
type Usage struct {
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
}

// NodePredicate is signed by the server when a node finishes.
type NodePredicate struct {
	RunID   string `json:"runId"`
	NodeKey string `json:"nodeKey"`
	Visit   int    `json:"visit"`
	// ItemIndex is set on a foreach child.
	ItemIndex             *int       `json:"itemIndex,omitempty"`
	Status                string     `json:"status"`
	Approvals             []Approval `json:"approvals"`
	EffectivePolicyDigest string     `json:"effectivePolicyDigest"`
	CostUSD               float64    `json:"costUsd"`
	FinishedAt            time.Time  `json:"finishedAt"`
}

// Approval is one decision on a review node.
type Approval struct {
	User     string    `json:"user"`
	Decision string    `json:"decision"`
	At       time.Time `json:"at"`
}

// RunPredicate is signed by the server when a run finishes.
type RunPredicate struct {
	RunID            string `json:"runId"`
	Workflow         string `json:"workflow"`
	WorkflowRevision string `json:"workflowRevision"`
	SnapshotDigest   string `json:"snapshotDigest"`
	// Source is how the run was started: manual, schedule, issue or
	// tracker (ADR 0041); empty for runs created before it was recorded.
	Source     string    `json:"source,omitempty"`
	Outcome    string    `json:"outcome"`
	CIResult   string    `json:"ciResult,omitempty"`
	CostUSD    float64   `json:"costUsd"`
	FinishedAt time.Time `json:"finishedAt"`
}

// BaseSecretScan is the outcome of scanning the files an agent was about
// to read (ADR 0054). It never holds a secret.
type BaseSecretScan struct {
	// Commit is the checkout that was scanned.
	Commit string `json:"commit"`
	// Result is "passed", "warned" (secrets found, the agent ran) or
	// "failed" (secrets found, the task stopped before the agent).
	Result string `json:"result"`
	// Findings counts the likely secrets found.
	Findings int `json:"findings,omitempty"`
}
