package resource

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/gowebpki/jcs"
)

// This file defines the spec of every v0.1 kind (DESIGN §6.1). Fields are the
// minimum the design references; later milestones extend them additively.

// OrganizationSpec is the root of the tree. One per installation.
type OrganizationSpec struct {
	DisplayName string `json:"displayName,omitempty"`
	// Admins hold org-admin (DESIGN §11.2).
	Admins []string `json:"admins,omitempty"`
}

// UnitSpec is a node of the org tree (center, department, team).
type UnitSpec struct {
	DisplayName string `json:"displayName,omitempty"`
	// Admins hold unit-admin over this unit and its subtree (DESIGN §11.2).
	Admins []string `json:"admins,omitempty"`
}

// ProjectSpec binds a repo to owners, job roles, packs and verification config.
type ProjectSpec struct {
	DisplayName   string   `json:"displayName,omitempty"`
	Repo          RepoRef  `json:"repo" jsonschema:"required"`
	DefaultBranch string   `json:"defaultBranch,omitempty" jsonschema:"default=main"`
	Owners        []string `json:"owners,omitempty"`
	Members       []string `json:"members,omitempty"`
	Viewers       []string `json:"viewers,omitempty"`
	// JobRoles maps a job role (BA, SA, Dev, QA…) to the users holding it.
	// Workflows in this project may only use these roles in runBy/approvers.
	JobRoles map[string][]string `json:"jobRoles,omitempty"`
	Packs    []PackUse           `json:"packs,omitempty"`
	Verify   *ProjectVerify      `json:"verify,omitempty"`
	// Schedules start workflows at times given by cron expressions, as
	// the user who applied the project (ADR 0036).
	Schedules map[string]Schedule `json:"schedules,omitempty"`
	// Chat posts the project's approval requests to a chat channel where
	// people can decide them (ADR 0037).
	Chat *ProjectChat `json:"chat,omitempty"`
	// Tracker is the issue tracker whose tickets start the project's
	// workflows and show their runs (ADR 0039).
	Tracker *ProjectTracker `json:"tracker,omitempty"`
	// RunsOn places the project's runner tasks (ADR 0042).
	RunsOn *RunsOn `json:"runsOn,omitempty"`
	// CI accepts results from a CI outside the SCM (Jenkins, Buildkite…)
	// at POST /hooks/ci/<project> (ADR 0057).
	CI *ProjectCI `json:"ci,omitempty"`
}

// CISecretPrefix starts every ProjectCI.WebhookSecretEnv.
const CISecretPrefix = "BLOOMERY_CI_"

// ProjectCI configures the generic CI webhook of a project (ADR 0057).
type ProjectCI struct {
	// WebhookSecretEnv names the secret the CI signs its requests with,
	// resolved on the server like every other secret (ADR 0038): from a
	// secret store mapped under that name, else the environment. The
	// prefix BLOOMERY_CI_ keeps a project from naming a secret meant for
	// something else.
	WebhookSecretEnv string `json:"webhookSecretEnv" jsonschema:"required,maxLength=128,pattern=^BLOOMERY_CI_[A-Z0-9_]+$"`
}

// ProjectTracker names the tracker project a Bloomery project takes
// tickets from.
type ProjectTracker struct {
	// Provider is a tracker provider configured on the server, such as jira.
	Provider string `json:"provider" jsonschema:"required,maxLength=32,pattern=^[a-z0-9][a-z0-9-]*$"`
	// Project is the tracker's project key (Jira: BILL). Events about
	// issues of other projects are refused.
	Project string `json:"project" jsonschema:"required,maxLength=64,pattern=^[A-Za-z][A-Za-z0-9_]*$"`
	// Transitions move the tickets runs were started from through the
	// tracker's workflow as the run goes (ADR 0064).
	Transitions *TrackerTransitions `json:"transitions,omitempty"`
}

// TrackerTransitions names the status a ticket moves to at each stage of
// the run it started (ADR 0064). A stage left empty moves nothing. A
// ticket only moves forward: started, review, then succeeded or failed.
type TrackerTransitions struct {
	// Started: the run was created.
	Started string `json:"started,omitempty" jsonschema:"maxLength=64"`
	// Review: the run opened its first merge request.
	Review string `json:"review,omitempty" jsonschema:"maxLength=64"`
	// Succeeded: the run succeeded.
	Succeeded string `json:"succeeded,omitempty" jsonschema:"maxLength=64"`
	// Failed: the run failed or was cancelled.
	Failed string `json:"failed,omitempty" jsonschema:"maxLength=64"`
}

// ProjectChat names where approval requests go.
type ProjectChat struct {
	// Provider is a chat provider configured on the server, such as slack.
	Provider string `json:"provider" jsonschema:"required,maxLength=32,pattern=^[a-z0-9][a-z0-9-]*$"`
	// Channel is the provider's channel id (for Slack, C0123456789; the
	// app must be a member of it).
	Channel string `json:"channel" jsonschema:"required,maxLength=80,pattern=^[A-Za-z0-9][A-Za-z0-9_.-]*$"`
}

// Schedule starts a workflow of the project on a cron schedule (ADR 0036).
type Schedule struct {
	// Workflow is the project's own workflow or one of its packs'.
	Workflow string `json:"workflow" jsonschema:"required,minLength=1"`
	// Cron has five fields (minute hour day-of-month month day-of-week) or
	// is @hourly, @daily, @weekly, @monthly or @yearly.
	Cron string `json:"cron" jsonschema:"required,minLength=1"`
	// Timezone is an IANA name such as Europe/Berlin (default UTC).
	Timezone string `json:"timezone,omitempty"`
	// Inputs are the run's inputs, as literal values.
	Inputs map[string]any `json:"inputs,omitempty"`
}

// RepoRef points at the project's repository.
type RepoRef struct {
	Provider string `json:"provider" jsonschema:"required,enum=local,enum=gitlab,enum=github,enum=bitbucket"`
	URL      string `json:"url" jsonschema:"required,minLength=1"`
}

// PackUse references a pack and pins its version with a semver constraint.
type PackUse struct {
	Name        string            `json:"name" jsonschema:"required"`
	Version     string            `json:"version" jsonschema:"required,description=semver constraint such as ^1.2"`
	RoleMapping map[string]string `json:"roleMapping,omitempty" jsonschema:"description=pack role → project job role"`
}

// ProjectVerify configures the verification commands (DESIGN §17).
type ProjectVerify struct {
	Commands       map[string]string `json:"commands,omitempty"`
	ProtectedPaths []string          `json:"protectedPaths,omitempty"`
	// SecretAllow lists paths (globs, ** for any depth) the secret scan
	// skips, such as fixtures with fake keys (ADR 0032).
	SecretAllow []string `json:"secretAllow,omitempty"`
}

// PolicyBody is the two-part policy shape (DESIGN §10.1), used by the Policy
// kind and inline in Pack, Workflow and workflow nodes. Keys are policy
// fields from the registry, nested by their dotted path ({agent: {maxTurns: 40}}).
type PolicyBody struct {
	Mandatory map[string]any `json:"mandatory,omitempty" jsonschema:"description=lower layers may only tighten these"`
	Defaults  map[string]any `json:"defaults,omitempty" jsonschema:"description=lower layers may override, clamped by mandatory"`
}

// PolicySpec is a Policy resource. At most one Policy per scope.
type PolicySpec struct {
	PolicyBody
	// WhenStartedBy adds layers for runs from one source only (ADR 0041),
	// keyed by RunSource.
	WhenStartedBy map[string]PolicyBody `json:"whenStartedBy,omitempty" jsonschema:"description=extra layers for runs from one source: manual, schedule, issue or tracker"`
}

// How a run was started (ADR 0041).
const (
	RunSourceManual   = "manual"
	RunSourceSchedule = "schedule"
	RunSourceIssue    = "issue"
	RunSourceTracker  = "tracker"
)

// RunSources lists every run source.
var RunSources = []string{RunSourceManual, RunSourceSchedule, RunSourceIssue, RunSourceTracker}

// UntrustedRunSource reports whether runs from source take their inputs
// from text written outside the organization.
func UntrustedRunSource(source string) bool {
	return source == RunSourceIssue || source == RunSourceTracker
}

// PackSpec is a versioned methodology bundle (DESIGN §6.3).
type PackSpec struct {
	Version       string         `json:"version" jsonschema:"required,description=semver"`
	Roles         []string       `json:"roles,omitempty"`
	ArtifactTypes []ArtifactType `json:"artifactTypes,omitempty"`
	Workflows     []PackWorkflow `json:"workflows,omitempty"`
	AgentProfiles []Ref          `json:"agentProfiles,omitempty"`
	Skills        []Ref          `json:"skills,omitempty"`
	Policy        *PolicyBody    `json:"policy,omitempty"`
	// CheckRules are the rule files the project's checks read (lint
	// configuration, architecture rules), mounted read-only into the
	// sandbox at CheckRulesMount/<pack> (ADR 0050).
	CheckRules *CheckRules `json:"checkRules,omitempty"`
	// Holdout is a check the agent never sees: a bundle mounted only in a
	// sandbox created after the agent's sandbox is gone, run on the
	// task's commit, reported as passed or failed only (ADR 0058).
	Holdout *Holdout `json:"holdout,omitempty"`
}

// HoldoutMount is where a task's holdout bundles are mounted, one
// directory per pack, only in the sandbox that runs them; the
// BLOOMERY_HOLDOUT variable holds the pack's directory while its command
// runs (ADR 0058).
const HoldoutMount = "/bloomery/holdout"

// Holdout pins a bundle of hidden checks and the command that runs them
// (ADR 0058).
type Holdout struct {
	Digest string `json:"digest" jsonschema:"required,pattern=^sha256:[0-9a-f]{64}$,description=from bloomery holdout push"`
	// Run is a shell command, run in the work tree of the task's commit.
	Run string `json:"run" jsonschema:"required,minLength=1,maxLength=4096,description=e.g. sh $BLOOMERY_HOLDOUT/run.sh"`
}

// CheckRulesMount is where a run's check rules are mounted in the sandbox,
// one directory per pack; the BLOOMERY_CHECK_RULES variable holds it.
const CheckRulesMount = "/bloomery/check-rules"

// CheckRules pins a bundle of rule files by digest (ADR 0050).
type CheckRules struct {
	Digest string `json:"digest" jsonschema:"required,pattern=^sha256:[0-9a-f]{64}$,description=from bloomery check-rules push"`
}

// PackWorkflow is a workflow shipped in a pack (ADR 0031). A project that
// uses the pack runs it by name unless it defines its own of that name.
type PackWorkflow struct {
	Name string       `json:"name" jsonschema:"required,maxLength=63,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	Spec WorkflowSpec `json:"spec" jsonschema:"required"`
}

// ArtifactType declares an artifact contract (DESIGN §17.3).
type ArtifactType struct {
	Name   string          `json:"name" jsonschema:"required"`
	Path   string          `json:"path" jsonschema:"required"`
	Schema *ArtifactSchema `json:"schema,omitempty"`
}

// ArtifactSchema constrains an artifact's content.
type ArtifactSchema struct {
	RequiredHeadings []string       `json:"requiredHeadings,omitempty"`
	JSONSchema       map[string]any `json:"jsonSchema,omitempty"`
}

// Ref is a reference to a file, a resource name or an OCI artifact.
type Ref struct {
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
}

// WorkflowSpec is a process graph (DESIGN §8).
type WorkflowSpec struct {
	Inputs map[string]InputSpec `json:"inputs,omitempty"`
	Policy *PolicyBody          `json:"policy,omitempty"`
	Start  string               `json:"start" jsonschema:"required"`
	Nodes  map[string]Node      `json:"nodes" jsonschema:"required,minProperties=1"`
	// OnBaseMoved says what happens when the default branch moved past the
	// run's base commit before integrating or opening an MR (DESIGN §18.1).
	OnBaseMoved string `json:"onBaseMoved,omitempty" jsonschema:"enum=ignore,enum=fail,default=ignore"`
	// Triggers lets SCM events start the workflow (ADR 0029).
	Triggers *Triggers `json:"triggers,omitempty"`
	// Outputs are rendered when a run succeeds; a subflow node calling the
	// workflow gets them as its outputs (ADR 0044).
	Outputs map[string]string `json:"outputs,omitempty"`
}

// Triggers are the SCM events that may start a workflow (ADR 0029).
type Triggers struct {
	// Issue accepts "/bloomery run <workflow>" comments and, with Label,
	// a label added to an issue or pull request.
	Issue *IssueTrigger `json:"issue,omitempty"`
}

// IssueTrigger starts the workflow from an issue or pull request.
type IssueTrigger struct {
	// Label, when set, starts a run when someone adds it.
	Label string `json:"label,omitempty" jsonschema:"minLength=1,maxLength=100"`
	// Inputs fills string inputs from ${{ }} templates over issue
	// (number, title, body, url, author, actor, labels).
	Inputs map[string]string `json:"inputs,omitempty"`
}

// Integrate.OnConflict values.
const (
	OnConflictFail     = "fail"
	OnConflictAgentFix = "agentFix"
)

// OnBaseMoved values.
const (
	BaseMovedIgnore = "ignore"
	BaseMovedFail   = "fail"
)

// InputSpec declares a workflow input.
type InputSpec struct {
	Type     string         `json:"type" jsonschema:"required,enum=string,enum=number,enum=integer,enum=boolean,enum=array,enum=object"`
	Required bool           `json:"required,omitempty"`
	Items    map[string]any `json:"items,omitempty"`
}

// Node types in v0.1 (DESIGN §8.2).
const (
	NodeAgent   = "agent"
	NodeScript  = "script"
	NodeGate    = "gate"
	NodeHuman   = "human"
	NodeWait    = "wait"
	NodeForeach = "foreach"
	NodeAction  = "action"
	// NodeSubflow runs another workflow as a child run (ADR 0044).
	NodeSubflow = "subflow"
)

// MaxSubflowDepth is how many levels of subflows may nest below a run
// started by a person, a schedule or an event (ADR 0044).
const MaxSubflowDepth = 3

// Node is one workflow node. Which fields apply depends on Type; the
// workflow validator rejects fields that do not belong to the type.
type Node struct {
	Type string `json:"type" jsonschema:"required,enum=agent,enum=script,enum=gate,enum=human,enum=wait,enum=foreach,enum=action,enum=subflow"`
	Next string `json:"next,omitempty"`
	// RunBy is the job role allowed to trigger or re-run the node.
	RunBy  string      `json:"runBy,omitempty"`
	Policy *PolicyBody `json:"policy,omitempty" jsonschema:"description=Node policy layer"`
	// RunsOn places the node's tasks: agent, script, and a foreach's
	// integrate task (ADR 0042).
	RunsOn *RunsOn `json:"runsOn,omitempty"`

	// agent
	Agent    string   `json:"agent,omitempty" jsonschema:"description=AgentProfile name"`
	Prompt   string   `json:"prompt,omitempty"`
	Produces []string `json:"produces,omitempty"`
	Verify   bool     `json:"verify,omitempty"`
	// OutputsSchema validates .bloomery/outputs.json (DESIGN §15.3).
	OutputsSchema map[string]any `json:"outputsSchema,omitempty"`
	// Context is what the runner gives the agent before it starts.
	Context *NodeContext `json:"context,omitempty"`
	// Lessons lets the agent propose lessons for people to review; an
	// approved lesson becomes searchable knowledge (ADR 0026).
	Lessons *NodeLessons `json:"lessons,omitempty"`

	// script
	Run     string `json:"run,omitempty"`
	Sandbox string `json:"sandbox,omitempty" jsonschema:"description=SandboxTemplate name"`
	// SandboxOptional runs the node in the runner's default sandbox when
	// the project sees no SandboxTemplate named Sandbox, so a pack can
	// name a template that only some projects define (ADR 0079).
	SandboxOptional bool   `json:"sandboxOptional,omitempty"`
	DataPlan        string `json:"dataPlan,omitempty"`

	// gate
	When      string `json:"when,omitempty"`
	Then      string `json:"then,omitempty"`
	Else      string `json:"else,omitempty"`
	MaxVisits int    `json:"maxVisits,omitempty" jsonschema:"minimum=1"`

	// human
	Approvers          *Approvers     `json:"approvers,omitempty"`
	SeparationOfDuties bool           `json:"separationOfDuties,omitempty"`
	OnReject           *OnReject      `json:"onReject,omitempty"`
	Form               map[string]any `json:"form,omitempty" jsonschema:"description=JSON Schema of the input form"`

	// wait
	Signal  string `json:"signal,omitempty"`
	Match   string `json:"match,omitempty"`
	Timeout string `json:"timeout,omitempty" jsonschema:"description=Go duration such as 2h"`
	// FailOn lists signals that fail the wait, such as ci.pipeline.failed
	// (ADR 0035).
	FailOn []string `json:"failOn,omitempty"`

	// foreach
	Items       string     `json:"items,omitempty"`
	MaxParallel int        `json:"maxParallel,omitempty" jsonschema:"minimum=1"`
	Integrate   *Integrate `json:"integrate,omitempty"`
	Template    *Node      `json:"template,omitempty"`

	// action; With is also a subflow's inputs
	Action string         `json:"action,omitempty"`
	With   map[string]any `json:"with,omitempty"`

	// subflow (ADR 0044)
	Workflow string `json:"workflow,omitempty" jsonschema:"description=Workflow of the same project or its packs to run as a child run"`
}

// NodeContext is what an agent node reads before it starts.
type NodeContext struct {
	// Knowledge queries are resolved by the runner when the task starts;
	// the passages are written to the workspace and listed in the task
	// attestation (ADR 0026).
	Knowledge []KnowledgeQuery `json:"knowledge,omitempty" jsonschema:"maxItems=5"`
	// KnowledgeSearch lets the agent search on demand through the
	// runner's bloomery-knowledge MCP server (ADR 0026). Policy
	// knowledge.requirePinned forbids it.
	KnowledgeSearch *KnowledgeSearch `json:"knowledgeSearch,omitempty"`
}

// NodeLessons bounds the lessons an agent node may propose.
type NodeLessons struct {
	// Max is the number of lessons one task may propose
	// (DefaultNodeLessons when 0).
	Max int `json:"max,omitempty" jsonschema:"minimum=1,maximum=10"`
	// AppliesTo lists the scopes a lesson may target, relative to the
	// run's project: project, unit (the project's unit, or the
	// organization for a project directly under it) and org. Empty means
	// project only.
	AppliesTo []string `json:"appliesTo,omitempty" jsonschema:"uniqueItems=true"`
}

// Lesson targets and bounds (ADR 0026).
const (
	LessonProject      = "project"
	LessonUnit         = "unit"
	LessonOrg          = "org"
	DefaultNodeLessons = 3
	MaxNodeLessons     = 10
	MaxLessonTitle     = 200
	MaxLessonBody      = 4000
)

// LessonTargets are the valid NodeLessons.AppliesTo values.
var LessonTargets = []string{LessonProject, LessonUnit, LessonOrg}

// KnowledgeSearch bounds an agent's on-demand knowledge search.
type KnowledgeSearch struct {
	// Sources narrows every search to these source names; empty means
	// every source the project may read.
	Sources []string `json:"sources,omitempty"`
	// MaxCalls caps the search and get calls of one task
	// (DefaultKnowledgeCalls when 0).
	MaxCalls int `json:"maxCalls,omitempty" jsonschema:"minimum=1,maximum=100"`
}

// KnowledgeQuery is a search in the project's knowledge sources, or with
// All every document of the named sources (ADR 0052).
type KnowledgeQuery struct {
	// Query is a template, rendered when the task is created. Required
	// unless All is set.
	Query string `json:"query,omitempty"`
	// Sources narrows the search to these source names; empty means every
	// source the project may read. Required with All.
	Sources []string `json:"sources,omitempty"`
	// K is the number of passages (DefaultKnowledgePassages when 0). Not
	// with All.
	K int `json:"k,omitempty" jsonschema:"minimum=1,maximum=20"`
	// All gives the agent every document of Sources, newest first, up to
	// MaxKnowledgeAllBytes, instead of searching: for short sources every
	// task must see, such as approved lessons.
	All bool `json:"all,omitempty"`
}

// Bounds of a node's knowledge context and of any knowledge search.
const (
	MaxNodeKnowledgeQueries  = 5
	DefaultKnowledgePassages = 8
	MaxNodeKnowledgePassages = 20
	MaxKnowledgeQueryBytes   = 1000
	// MaxKnowledgeAllBytes bounds the text an All query returns.
	MaxKnowledgeAllBytes  = 32 << 10
	DefaultKnowledgeCalls = 20
	MaxKnowledgeCalls     = 100
)

// ReservedKnowledgeMCPServer names the runner's builtin MCP server for
// knowledge search; no McpServer resource may take the name (ADR 0026).
const ReservedKnowledgeMCPServer = "bloomery-knowledge"

// Approvers says who must approve a human node and how many.
type Approvers struct {
	Role  string `json:"role" jsonschema:"required"`
	Count int    `json:"count,omitempty" jsonschema:"minimum=1,default=1"`
}

// OnReject routes a rejection back to an earlier node.
type OnReject struct {
	Goto       string `json:"goto" jsonschema:"required"`
	MaxRejects int    `json:"maxRejects" jsonschema:"required,minimum=1"`
}

// Integrate configures how foreach children are merged (DESIGN §18.1).
type Integrate struct {
	Strategy string `json:"strategy,omitempty" jsonschema:"enum=sequential,default=sequential"`
	// OnConflict is fail, or agentFix: the template's agent resolves the
	// conflict (ADR 0047).
	OnConflict string `json:"onConflict,omitempty" jsonschema:"enum=fail,enum=agentFix,default=fail"`
	// Verify runs the project's checks on the merged commit before it is
	// pushed (ADR 0045).
	Verify bool `json:"verify,omitempty"`
}

// AgentProfileSpec binds a harness, model, tools, MCP servers and skills.
type AgentProfileSpec struct {
	Harness      string   `json:"harness" jsonschema:"required"`
	Model        string   `json:"model,omitempty"`
	MaxTurns     int      `json:"maxTurns,omitempty" jsonschema:"minimum=1"`
	AllowedTools []string `json:"allowedTools,omitempty"`
	McpServers   []string `json:"mcpServers,omitempty"`
	Skills       []string `json:"skills,omitempty"`
}

// SandboxTemplateSpec describes a sandbox image and resources (DESIGN §13.4).
type SandboxTemplateSpec struct {
	Image     string   `json:"image" jsonschema:"required,minLength=1"`
	Setup     []string `json:"setup,omitempty"`
	Isolation string   `json:"isolation,omitempty" jsonschema:"enum=process,enum=container,enum=microvm"`
	CPU       int      `json:"cpu,omitempty" jsonschema:"minimum=1"`
	MemoryMB  int      `json:"memoryMB,omitempty" jsonschema:"minimum=64"`
	DiskMB    int      `json:"diskMB,omitempty" jsonschema:"minimum=64"`
	Caches    []string `json:"caches,omitempty"`
}

// DataPlanSpec describes sandbox data (DESIGN §14).
type DataPlanSpec struct {
	Mode string    `json:"mode" jsonschema:"required,enum=none,enum=seed,enum=branch,enum=sharedReadOnly"`
	Seed *SeedData `json:"seed,omitempty"`
}

// SeedData is the `seed` data mode.
type SeedData struct {
	Image    string            `json:"image" jsonschema:"required"`
	Fixtures []string          `json:"fixtures,omitempty" jsonschema:"description=workspace paths loaded in order through the image's init directory"`
	Env      map[string]string `json:"env,omitempty" jsonschema:"description=database container environment; also passed to sandbox commands"`
	Port     int               `json:"port,omitempty" jsonschema:"minimum=1,maximum=65535,description=default: guessed from well-known images"`
}

// RunnerPoolSpec names a pool of runners and says which projects may use
// it (ADR 0042). Runners join a pool with a join token an org-admin made.
type RunnerPoolSpec struct {
	AllowedProjects []string `json:"allowedProjects,omitempty" jsonschema:"description=projects under the pool's scope that may use it; empty means all of them"`
}

// DefaultRunnerPool always exists; tasks run there unless runsOn says
// otherwise. A RunnerPool of that name narrows who may use it.
const DefaultRunnerPool = "default"

// RunsOn places a project's or a node's tasks (ADR 0042).
type RunsOn struct {
	// Pool is a RunnerPool name; a node's overrides its project's.
	Pool string `json:"pool,omitempty" jsonschema:"maxLength=63,pattern=^[a-z0-9]([a-z0-9-]*[a-z0-9])?$"`
	// Labels must all be declared by the runner (gpu, arm64); they pick
	// capabilities and are never a security boundary.
	Labels []string `json:"labels,omitempty" jsonschema:"uniqueItems=true"`
}

// SkillSpec references an Agent Skills directory.
type SkillSpec struct {
	// Digest names the bundle pushed with `bloomery skill push` (ADR 0025).
	Digest string `json:"digest,omitempty" jsonschema:"pattern=^sha256:[a-f0-9]{64}$"`
	// Ref is a free-form note on where the bundle comes from; Source is
	// what the server fetches (ADR 0076).
	Ref string `json:"ref,omitempty" jsonschema:"description=informational; use source to have the server fetch the bundle"`
	// Source is a git commit or OCI artifact the server fetches the bundle
	// from when the Skill is applied; Digest is then required and must
	// match what it fetched (ADR 0076).
	Source      *SkillSource `json:"source,omitempty"`
	Version     string       `json:"version,omitempty"`
	Description string       `json:"description,omitempty" jsonschema:"maxLength=1024"`
	// Owners may approve the skill's bundles (not the bundle's author). Empty:
	// anyone who may apply resources at the skill's scope.
	Owners []string `json:"owners,omitempty"`
	// SharedWith lets other units or projects (and their subtrees) see the
	// skill, read-only.
	SharedWith []string `json:"sharedWith,omitempty"`
	// Deprecated, when set, is shown to people starting runs that use it.
	Deprecated string `json:"deprecated,omitempty" jsonschema:"maxLength=512"`
	// Sunset is the first day (YYYY-MM-DD, UTC) new runs may no longer use it.
	Sunset string `json:"sunset,omitempty" jsonschema:"pattern=^[0-9]{4}-[0-9]{2}-[0-9]{2}$"`
}

// SkillSource is where the server fetches a skill bundle from (ADR 0076):
// exactly one of Git and OCI.
type SkillSource struct {
	Git *GitSource `json:"git,omitempty"`
	// OCI is an artifact reference, registry/repo:tag or
	// registry/repo@sha256:<hex>, without a scheme.
	OCI string `json:"oci,omitempty" jsonschema:"maxLength=512"`
}

// GitSource is a directory of a repository at one commit.
type GitSource struct {
	// URL is an https:// repository URL (http:// only for loopback hosts).
	URL string `json:"url" jsonschema:"required,maxLength=512"`
	// Commit is a full commit id; branches and tags move, so they are not
	// accepted.
	Commit string `json:"commit" jsonschema:"required,pattern=^([a-f0-9]{40}|[a-f0-9]{64})$"`
	// Path is the skill's directory in the repository; empty is the root.
	Path string `json:"path,omitempty" jsonschema:"maxLength=512"`
}

// FrozenSkill is a skill as a run snapshot freezes it (ADR 0025).
type FrozenSkill struct {
	Digest   string `json:"digest"`
	RiskTier int    `json:"riskTier"`
	// Source is SkillSource.String() of the Skill, empty for a pushed
	// bundle (ADR 0076).
	Source string `json:"source,omitempty"`
}

// McpServerSpec declares an allowed MCP server.
type McpServerSpec struct {
	Transport string   `json:"transport" jsonschema:"required,enum=stdio,enum=http"`
	URL       string   `json:"url,omitempty"`
	Command   []string `json:"command,omitempty"`
	// Image runs a stdio server as a helper container next to the sandbox,
	// pinned by digest (<repo>[:tag]@sha256:<hex>); Command then replaces
	// the image's default arguments. The agent reaches it through the
	// runner's MCP gateway (ADR 0076).
	Image string `json:"image,omitempty" jsonschema:"maxLength=512"`
	// Env are plain, reviewed variables of an image server. Credentials
	// come from runner.yaml mcpServers.<name>.envFromSecrets, never here.
	Env map[string]string `json:"env,omitempty"`
	// Egress is an image server's own host:port allowlist; empty: no
	// network.
	Egress []string `json:"egress,omitempty" jsonschema:"uniqueItems=true"`
	// ToolPins are the reviewed tools: name → hex sha256 of the JCS form of
	// name, description and input schema (`bloomery mcp pin`). When set, the
	// runner's MCP gateway refuses other tools and fails the task if the
	// server's tools change (ADR 0025). http and image servers only.
	ToolPins    map[string]string `json:"toolPins,omitempty"`
	Description string            `json:"description,omitempty" jsonschema:"maxLength=1024"`
	// Owners may approve the server's spec (not its author). Empty: anyone
	// who may apply resources at its scope (ADR 0027). Users, unit:<path>
	// or project:<name>.
	Owners []string `json:"owners,omitempty"`
}

// Data classifications of knowledge, from the least to the most sensitive
// (ADR 0026).
const (
	ClassificationPublic       = "public"
	ClassificationInternal     = "internal"
	ClassificationConfidential = "confidential"
	ClassificationRestricted   = "restricted"
)

// Classifications lists the data classifications from the least to the
// most sensitive.
var Classifications = []string{ClassificationPublic, ClassificationInternal, ClassificationConfidential, ClassificationRestricted}

// KnowledgeSourceSpec is a set of documents agents may read (ADR 0026).
type KnowledgeSourceSpec struct {
	// Connector names a connector configured on the server
	// (server.yaml knowledge.connectors), which sets what sources may read.
	Connector string `json:"connector" jsonschema:"required,pattern=^[a-z0-9][a-z0-9-]*$,maxLength=63"`
	// Config picks what to read, within the connector's limits.
	Config map[string]any `json:"config,omitempty"`
	Sync   *KnowledgeSync `json:"sync,omitempty"`
	// Classification is the most sensitive data the documents hold
	// (internal when unset); policy knowledge.maxClassification limits
	// which projects may read them.
	Classification string `json:"classification,omitempty" jsonschema:"enum=public,enum=internal,enum=confidential,enum=restricted"`
	Description    string `json:"description,omitempty" jsonschema:"maxLength=1024"`
	// SharedWith lets other units or projects (and their subtrees) read
	// the source.
	SharedWith []string `json:"sharedWith,omitempty" jsonschema:"uniqueItems=true"`
}

// KnowledgeSync says how often a source is read again.
type KnowledgeSync struct {
	// Every is a Go duration of at least 5m (1h when unset). It bounds how
	// long a removed document stays searchable.
	Every string `json:"every,omitempty" jsonschema:"description=Go duration such as 1h"`
}

// ClassificationOf returns the source's classification, internal when unset.
func (s KnowledgeSourceSpec) ClassificationOf() string {
	if s.Classification == "" {
		return ClassificationInternal
	}
	return s.Classification
}

// WebhookSpec subscribes a URL to events (DESIGN §21).
type WebhookSpec struct {
	URL       string   `json:"url" jsonschema:"required,format=uri"`
	Events    []string `json:"events" jsonschema:"required,minItems=1"`
	SecretRef string   `json:"secretRef" jsonschema:"required,description=name of the secret used to sign deliveries"`
}

// PluginInstallSpec installs an external plugin (DESIGN §23.3).
type PluginInstallSpec struct {
	Ref    string         `json:"ref" jsonschema:"required,pattern=^oci://[^@]+$"`
	Digest string         `json:"digest" jsonschema:"required,pattern=^sha256:[a-f0-9]{64}$"`
	Config map[string]any `json:"config,omitempty"`
	// Env names server environment variables the plugin may read.
	Env []string `json:"env,omitempty"`
}

// Digest is what an McpServer approval covers (ADR 0027): sha256 of the JCS
// form of the spec without owners and description, as "sha256:<hex>".
func (s McpServerSpec) Digest() (string, error) {
	s.Owners, s.Description = nil, ""
	raw, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("encode MCP server spec: %w", err)
	}
	canon, err := jcs.Transform(raw)
	if err != nil {
		return "", fmt.Errorf("canonicalize MCP server spec: %w", err)
	}
	sum := sha256.Sum256(canon)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
