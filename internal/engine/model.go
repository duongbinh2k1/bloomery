package engine

import (
	"time"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// RunStatus is a run's lifecycle state (DESIGN §7.2).
type RunStatus string

// Run states.
const (
	RunPending   RunStatus = "pending"
	RunRunning   RunStatus = "running"
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
	RunCanceled  RunStatus = "canceled"
)

// Terminal reports whether the run has finished.
func (s RunStatus) Terminal() bool {
	return s == RunSucceeded || s == RunFailed || s == RunCanceled
}

// NodeStatus is a NodeInstance's lifecycle state (DESIGN §7.2).
type NodeStatus string

// Node states.
const (
	NodePending         NodeStatus = "pending"
	NodeReady           NodeStatus = "ready"
	NodeRunning         NodeStatus = "running"
	NodeSucceeded       NodeStatus = "succeeded"
	NodeFailed          NodeStatus = "failed"
	NodeRejected        NodeStatus = "rejected"
	NodeWaitingApproval NodeStatus = "waiting_approval"
	NodeWaitingSignal   NodeStatus = "waiting_signal"
	NodeBlocked         NodeStatus = "blocked"
	NodeCanceled        NodeStatus = "canceled"
	NodeSkipped         NodeStatus = "skipped"
)

// Active reports whether the node still needs the engine's attention.
func (s NodeStatus) Active() bool {
	switch s {
	case NodePending, NodeReady, NodeRunning, NodeWaitingApproval, NodeWaitingSignal, NodeBlocked:
		return true
	default:
		return false
	}
}

// TaskStatus is a task's lifecycle state (DESIGN §7.2).
type TaskStatus string

// Task states.
const (
	TaskQueued    TaskStatus = "queued"
	TaskLeased    TaskStatus = "leased"
	TaskRunning   TaskStatus = "running"
	TaskSucceeded TaskStatus = "succeeded"
	TaskFailed    TaskStatus = "failed"
	TaskCanceled  TaskStatus = "canceled"
)

// Active reports whether the task has not finished.
func (s TaskStatus) Active() bool { return s == TaskQueued || s == TaskLeased || s == TaskRunning }

// Task kinds.
const (
	TaskKindAgent  = "agent"
	TaskKindScript = "script"
	TaskKindAction = "action"
	// TaskKindIntegrate merges a foreach node's child branches (DESIGN §18.1).
	TaskKindIntegrate = "integrate"
)

// What touching a protected path does (verify.onProtectedChange, ADR 0040).
const (
	ProtectedChangeFail   = "fail"
	ProtectedChangeReview = "review"
)

// ProtectedReview is what a task node waits for when its agent changed
// protected paths under verify.onProtectedChange: review (ADR 0040): one
// approval from a holder of each role.
type ProtectedReview struct {
	Files []string `json:"files"`
	Roles []string `json:"roles"`
}

// Approval decisions.
const (
	DecisionApprove = "approve"
	DecisionReject  = "reject"
)

// Error codes recorded on failed nodes and runs.
const (
	ErrCodeMaxVisits  = "max_visits_exceeded"
	ErrCodeMaxRejects = "max_rejects_exceeded"
	ErrCodeRejected   = "rejected"
	ErrCodeTimeout    = "timeout"
	// ErrCodeSignalFailed marks a wait that received one of its failOn
	// signals (ADR 0035).
	ErrCodeSignalFailed = "signal_failed"
	ErrCodeExpression   = "expression_error"
	ErrCodeTaskFailed   = "task_failed"
	ErrCodeNodeFailed   = "node_failed"
	ErrCodeTaskCanceled = "task_canceled"
	ErrCodeUnsupported  = "unsupported_node"
	// ErrCodeBudget marks a node blocked(budget) (DESIGN §16.2).
	ErrCodeBudget = "budget_exceeded"
	// ErrCodeMergeConflict marks a foreach whose children's branches do not
	// merge (integrate.onConflict: fail).
	ErrCodeMergeConflict = "merge_conflict"
	// ErrCodeBaseMoved marks a node failed by onBaseMoved: fail (DESIGN §18.1).
	ErrCodeBaseMoved = "base_moved"
	// ErrCodeSubflowFailed marks a subflow node whose child run failed or
	// was canceled (ADR 0044).
	ErrCodeSubflowFailed = "subflow_failed"
	// ErrCodeCanceled marks a canceled run.
	ErrCodeCanceled = "canceled"
)

// Error explains why a node or run failed.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Node is the node key that caused a run failure.
	Node string `json:"node,omitempty"`
}

// Snapshot is frozen at run creation (DESIGN §6, §10.3): later changes to
// the workflow or policy do not affect the run.
type Snapshot struct {
	Project            string `json:"project"`
	Workflow           string `json:"workflow"`
	WorkflowGeneration int64  `json:"workflowGeneration"`
	// WorkflowSource is where the workflow came from: "project", or
	// "pack/<name>@<version>" for a workflow shipped in a pack (ADR 0031).
	// WorkflowGeneration is then the pack's generation.
	WorkflowSource string           `json:"workflowSource,omitempty"`
	Spec           api.WorkflowSpec `json:"spec"`
	// PolicyLayers are the layers down to the Workflow, then those the
	// Policies set for the run's Source (ADR 0041); the Node layer is added
	// at task creation.
	PolicyLayers []policy.Layer `json:"policyLayers"`
	// Policy is the effective policy of PolicyLayers.
	Policy PolicyValues `json:"policy"`
	// BaseCommit is the head of Repo.DefaultBranch when the run started;
	// empty for workflows that never touch the repository (ADR 0012).
	BaseCommit string `json:"baseCommit"`
	// Repo is the project's repository.
	Repo RepoSnapshot `json:"repo"`
	// AgentProfiles, SandboxTemplates and DataPlans are the resources the
	// workflow references, frozen by name (ADR 0012).
	AgentProfiles    map[string]api.AgentProfileSpec    `json:"agentProfiles,omitempty"`
	SandboxTemplates map[string]api.SandboxTemplateSpec `json:"sandboxTemplates,omitempty"`
	DataPlans        map[string]api.DataPlanSpec        `json:"dataPlans,omitempty"`
	// Skills are the bundle digests of the profiles' skills, by name,
	// frozen when the run starts (ADR 0025).
	Skills map[string]api.FrozenSkill `json:"skills,omitempty"`
	// McpServers are the profiles' MCP servers, by name (ADR 0025).
	McpServers map[string]api.McpServerSpec `json:"mcpServers,omitempty"`
	// Warnings were raised when the run started (deprecated skills,
	// optional sandbox templates the project lacks).
	Warnings []string `json:"warnings,omitempty"`
	// ArtifactTypes are the packs' artifact contracts by name (DESIGN §17.3).
	ArtifactTypes map[string]api.ArtifactType `json:"artifactTypes,omitempty"`
	// Packs are the names of the project's packs, for metrics filters.
	Packs []string `json:"packs,omitempty"`
	// CheckRules are the packs' check rule bundle digests by pack name,
	// frozen when the run starts (ADR 0050).
	CheckRules map[string]string `json:"checkRules,omitempty"`
	// Holdouts are the packs' holdout checks by pack name, frozen when the
	// run starts (ADR 0058).
	Holdouts map[string]api.Holdout `json:"holdouts,omitempty"`
	// Verify is the project's verification configuration (DESIGN §17).
	Verify *api.ProjectVerify `json:"verify,omitempty"`
	// Source is how the run was started, one of api.RunSources (ADR 0041);
	// empty in runs created before it was recorded.
	Source string `json:"source,omitempty"`
	// UntrustedInputs names the inputs rendered from text written outside
	// the organization (runs from issues and tickets), sorted.
	UntrustedInputs []string `json:"untrustedInputs,omitempty"`
	// RunsOn is the project's placement of its runner tasks (ADR 0042).
	RunsOn *api.RunsOn `json:"runsOn,omitempty"`
	// Subflows are the workflows the run's subflow nodes call, frozen with
	// it, by name (ADR 0044).
	Subflows map[string]FrozenSubflow `json:"subflows,omitempty"`
}

// FrozenSubflow is a called workflow as it was when the calling run
// started: a child run's snapshot without its base commit.
type FrozenSubflow struct {
	WorkflowRevID string   `json:"workflowRevId"`
	Snapshot      Snapshot `json:"snapshot"`
}

// RepoSnapshot is the repository a run works on.
type RepoSnapshot struct {
	Provider      string `json:"provider"`
	URL           string `json:"url"`
	DefaultBranch string `json:"defaultBranch"`
}

// PolicyValues is the stored part of an effective policy.
type PolicyValues struct {
	Values    map[string]any `json:"values"`
	Mandatory map[string]any `json:"mandatory"`
}

// Run is the run row as the reconciler sees it.
type Run struct {
	ID              string
	Status          RunStatus
	Inputs          map[string]any
	TriggeredBy     string
	Branch          string
	CancelRequested bool
	CancelReason    string
	// CostUSD is what the run's tasks were charged; BudgetUSD a raised run
	// ceiling replacing budget.runUsdMax (nil: the policy value).
	CostUSD   float64
	BudgetUSD *float64
	Version   int64
	// Depth counts the subflows above the run: 0 for a top-level run.
	Depth int
}

// ParentRun is the run whose subflow node started this one (ADR 0044).
type ParentRun struct {
	ID     string
	Status RunStatus
}

// ChildRun is a run a subflow node started (ADR 0044).
type ChildRun struct {
	ID      string
	NodeID  string
	Status  RunStatus
	Outputs map[string]any
	Error   *Error
}

// Node is one NodeInstance.
type Node struct {
	ID          string
	Key         string
	Visit       int
	Type        string
	Status      NodeStatus
	Outputs     map[string]any
	Error       *Error
	Feedback    string
	TriggeredBy string
	ReadyAt     time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
	// WaitingSince is when this visit started waiting for approval: a
	// human node, or a task node whose protected changes need review
	// (ADR 0059). Nil for a visit that never waited.
	WaitingSince *time.Time
	// CostUSD is what this visit's tasks were charged; BudgetUSD a raised
	// node ceiling replacing budget.nodeUsdMax (nil: the policy value).
	CostUSD   float64
	BudgetUSD *float64
	Version   int64
	// ItemIndex and ParentID are set on a foreach node's children: they
	// share the foreach's key and visit and run its template.
	ItemIndex *int
	ParentID  string
}

// Child reports whether n is a foreach child.
func (n Node) Child() bool { return n.ItemIndex != nil }

// Task is one attempt of runner or action work for a node.
type Task struct {
	ID      string
	NodeID  string
	Kind    string
	Status  TaskStatus
	Attempt int
	// Outputs are the node outputs reported by a succeeded task.
	Outputs map[string]any
	// ProtectedReview is set when the task's protected changes wait for
	// approval (ADR 0040).
	ProtectedReview *ProtectedReview
	Error           *Error
	// Changes are what a succeeded task's commits changed, as attested
	// (ADR 0046); nil when the task reported none.
	Changes *evidence.Changes
	// Commit is the head of Branch after the task pushed (ADR 0035).
	Commit     string
	Branch     string
	FinishedAt time.Time
	// Pool and ReqLabels say where the task runs (ADR 0042).
	Pool      string
	ReqLabels []string
}

// Approval is one person's decision on a human node.
type Approval struct {
	NodeID    string
	UserID    string
	Decision  string
	Comment   string
	CreatedAt time.Time
	// Form holds the values submitted on a node with a form (SubmitForm).
	Form map[string]any
	// Role is the job role a protected-change approval counts for (ADR
	// 0040); empty on human nodes.
	Role string
}

// Signal is an external event sent to a run.
type Signal struct {
	ID        string
	Name      string
	Payload   map[string]any
	Consumed  bool
	CreatedAt time.Time
}

// Artifact is a file a node produced.
type Artifact struct {
	NodeID string
	Name   string
	Path   string
	SHA256 string
}

// RunState is everything Reconcile reads about one run.
type RunState struct {
	Run       Run
	Nodes     []Node
	Tasks     []Task
	Approvals []Approval
	Signals   []Signal
	Artifacts []Artifact
	// Parent is set on a child run; Children are the runs this run's
	// subflow nodes started.
	Parent   *ParentRun
	Children []ChildRun
}

// NodeSpawn creates a new NodeInstance in state ready (pending when
// Pending is set: a foreach child waiting for a slot under maxParallel).
type NodeSpawn struct {
	Key         string
	Visit       int
	Type        string
	Feedback    string
	TriggeredBy string
	ItemIndex   *int
	ParentID    string
	Pending     bool
}

// NodeTransition moves an existing node to a new state. Version is the
// version read, for optimistic locking.
type NodeTransition struct {
	NodeID  string
	Version int64
	To      NodeStatus
	Outputs map[string]any
	Error   *Error
	// Start sets started_at to now; Finish sets finished_at to now.
	Start, Finish bool
}

// TaskSpec enqueues a task.
type TaskSpec struct {
	NodeID         string
	Kind           string
	Attempt        int
	IdempotencyKey string
	JobSpec        map[string]any
	// ReqHarness and ReqIsolation are what a runner must offer to lease the
	// task (DESIGN §12.2); ReqIsolation is a sandbox.Isolation rank.
	ReqHarness   string
	ReqIsolation int
	// Pool and ReqLabels place the task (ADR 0042): a runner of Pool that
	// declares every label. Empty Pool means the default pool.
	Pool      string
	ReqLabels []string
}

// SignalConsumption marks a signal as consumed by a node.
type SignalConsumption struct {
	SignalID string
	NodeID   string
}

// ArtifactSpec stores a server-generated artifact.
type ArtifactSpec struct {
	NodeID    string
	Name      string
	Path      string
	MediaType string
	Content   []byte
}

// RunTransition moves the run to a new state.
type RunTransition struct {
	Version int64
	To      RunStatus
	Error   *Error
	// Outputs are the workflow's outputs, set when it succeeds (ADR 0044).
	Outputs map[string]any
}

// ChildRunSpec starts a child run for a subflow node (ADR 0044).
type ChildRunSpec struct {
	NodeID        string
	Workflow      string
	WorkflowRevID string
	Snapshot      Snapshot
	Inputs        map[string]any
	TriggeredBy   string
	// BudgetUSD is the child's run ceiling; nil leaves its policy's.
	BudgetUSD *float64
}

// Event is an outbox event (DESIGN §21).
type Event struct {
	Type    string
	Subject string
	Data    map[string]any
}

// Event types emitted by the engine.
const (
	EventRunStarted     = "dev.bloomery.run.started"
	EventRunCompleted   = "dev.bloomery.run.completed"
	EventNodeCompleted  = "dev.bloomery.node.completed"
	EventBudgetExceeded = "dev.bloomery.budget.exceeded"
)

// Decision is what Reconcile wants applied, in one transaction (DESIGN §9.1).
type Decision struct {
	CreateNodes    []NodeSpawn
	Transitions    []NodeTransition
	EnqueueTasks   []TaskSpec
	CancelTasks    []string
	ConsumeSignals []SignalConsumption
	Artifacts      []ArtifactSpec
	RunTransition  *RunTransition
	StartRuns      []ChildRunSpec
	Events         []Event
	// WakeAt asks for another reconcile at that time (e.g. a wait timeout).
	WakeAt *time.Time
}

// Empty reports whether the decision changes nothing (WakeAt aside).
func (d Decision) Empty() bool {
	return len(d.CreateNodes) == 0 && len(d.Transitions) == 0 && len(d.EnqueueTasks) == 0 &&
		len(d.CancelTasks) == 0 && len(d.ConsumeSignals) == 0 && len(d.Artifacts) == 0 &&
		d.RunTransition == nil && len(d.StartRuns) == 0 && len(d.Events) == 0
}
