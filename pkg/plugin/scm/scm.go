// Package scm defines the SCMProvider plugin interface (DESIGN §18.2).
package scm

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a provider.
type Info struct {
	Name string `json:"name"`
	// BranchScopedTokens is true when IssueToken can restrict pushes to a
	// branch prefix.
	BranchScopedTokens bool `json:"branchScopedTokens"`
}

// RepoRef is a project's repository as written in Project.spec.repo.
type RepoRef struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
}

// TokenScope restricts an issued token.
type TokenScope struct {
	// PushPrefix is the only branch prefix the token may push to.
	PushPrefix string
	TTL        time.Duration
}

// Token is a short-lived credential for git and the SCM API. Value is empty
// for providers that need none (local).
type Token struct {
	Value     string
	ExpiresAt time.Time
}

// MRRequest opens a merge request.
type MRRequest struct {
	Repo         RepoRef
	SourceBranch string
	TargetBranch string
	Title        string
	Description  string
	// IdempotencyKey makes a repeated call return the same merge request.
	IdempotencyKey string
}

// MR is an opened merge request.
type MR struct {
	ID  string `json:"id"`
	URL string `json:"url"`
	// SourceSHA is the source branch head the merge request was opened at.
	SourceSHA string `json:"sourceSha"`
}

// MRRef points at an existing merge request.
type MRRef struct {
	Repo RepoRef
	ID   string
}

// Issue event kinds (ADR 0029).
const (
	// IssueLabeled: labels were added to an issue or pull request.
	IssueLabeled = "labeled"
	// IssueCommented: a comment was posted on an issue or pull request.
	IssueCommented = "commented"
)

// IssueEvent is something a person did on an issue or pull request
// (ADR 0029). The core decides what it means: a command in a comment, or a
// label a workflow listens for.
type IssueEvent struct {
	Kind string // IssueLabeled or IssueCommented
	// Sender is the provider login of whoever labeled or commented. It is
	// authentic: the webhook was verified.
	Sender string
	// SenderIsBot is true for apps and bots; the core ignores their events.
	SenderIsBot bool
	Number      string
	Title       string
	Body        string
	URL         string
	Author      string // login of the issue's author
	Labels      []string
	// AddedLabels are the labels added (IssueLabeled): one for GitHub,
	// which reports each label, several when GitLab reports one change
	// that adds more (ADR 0056).
	AddedLabels []string
	// Comment is the comment's text (IssueCommented).
	Comment string
}

// InboundEvent is a verified webhook mapped to a run signal or, when Issue
// is set, to an issue event (no signal).
type InboundEvent struct {
	Signal  string
	Branch  string
	Payload map[string]any
	// MergedMR is set when the event reports that the merge request with
	// this id (MR.ID) was merged; the server records it for process
	// metrics (DESIGN §22.2).
	MergedMR string
	// DeliveryID is the provider's id for this delivery, when it sends
	// one (GitLab: X-Gitlab-Event-UUID). The server ignores a second
	// delivery with the same id (replay protection, DESIGN §28).
	DeliveryID string
	// Issue is set for issue and comment events; Signal is then empty.
	Issue *IssueEvent
}

// Signals providers map inbound webhooks to. They are the same for every
// provider, so a workflow that waits for CI does not depend on the SCM.
// CI signals carry the payload {ref, sha, pipelineId, status}; a merged
// merge request carries {mergeRequest, sha}.
const (
	SignalPipelineSucceeded = "ci.pipeline.succeeded"
	SignalPipelineFailed    = "ci.pipeline.failed"
	SignalMRMerged          = "scm.mr.merged"
)

// Provider integrates one kind of SCM.
type Provider interface {
	Info() Info
	IssueToken(ctx context.Context, repo RepoRef, scope TokenScope) (Token, error)
	OpenMergeRequest(ctx context.Context, req MRRequest) (MR, error)
	CommentMergeRequest(ctx context.Context, mr MRRef, body string) error
	// CommentIssue replies on an issue or pull request by number (ADR
	// 0029); ErrNotFound when there is no such issue, ErrNotSupported for
	// providers without issues.
	CommentIssue(ctx context.Context, repo RepoRef, number, body string) error
	// GetBranchHead returns the commit a branch points at, or
	// ErrBranchNotFound.
	GetBranchHead(ctx context.Context, repo RepoRef, branch string) (string, error)
	VerifyInboundWebhook(r *http.Request) (InboundEvent, error)
}

// Errors providers return.
var (
	ErrBranchNotFound = errors.New("scm: branch not found")
	ErrNotFound       = errors.New("scm: not found")
	ErrNotSupported   = errors.New("scm: operation not supported")
	// ErrIgnoredEvent is a verified webhook that maps to no signal (for
	// example a pipeline that is still running); it is acknowledged.
	ErrIgnoredEvent = errors.New("scm: event maps to no signal")
)

// Builtins is the registry of builtin providers.
var Builtins = plugin.NewRegistry[Provider]("scm")
