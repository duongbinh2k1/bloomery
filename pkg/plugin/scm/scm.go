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

// InboundEvent is a verified webhook mapped to a run signal.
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
