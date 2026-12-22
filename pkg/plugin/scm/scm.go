// Package scm defines the SCMProvider plugin interface (DESIGN §18.2).
package scm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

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
	Value string
	// ExpiresAt is zero when the token does not expire.
	ExpiresAt time.Time
	// ID names the token for RevokeToken (ADR 0070). It is not a secret:
	// the server stores and logs it. It is empty when there is nothing to
	// revoke: the provider hands out a configured token (GitLab service
	// mode, a GitHub token, Bitbucket) or none (local).
	ID string
	// GitUser is the user name git sends with Value over HTTPS (HTTP
	// Basic); empty means DefaultGitUser. Bitbucket Cloud access tokens
	// need x-token-auth (ADR 0061).
	GitUser string
}

// DefaultGitUser is the git user name for a token that names none: GitLab
// documents it for OAuth tokens, and GitHub accepts any user name.
const DefaultGitUser = "oauth2"

// GitUsername is the user name git sends with the token.
func (t Token) GitUsername() string {
	if t.GitUser == "" {
		return DefaultGitUser
	}
	return t.GitUser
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
	// one (GitLab: Idempotency-Key). It must stay the same across retries
	// and differ between events. The server ignores a second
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

// Commit status states (ADR 0060). A status reports a finished result; there
// is no pending state.
const (
	StatusSuccess = "success"
	StatusFailure = "failure"
)

// EvidenceStatusName is the name of the status the server sets on a merge
// request's commit once its run's evidence exists (ADR 0060). Providers
// may rely on it to tell that status from CI's.
const EvidenceStatusName = "bloomery/evidence"

// Commit status limits (ADR 0060): GitLab accepts at most 255 characters
// of a status's description and target URL, and GitHub at most 65535 of a
// check run summary. A title stays one short line so that every SCM shows
// it whole.
const (
	MaxStatusName       = 255
	MaxStatusTitle      = 140
	MaxStatusSummary    = 65535
	MaxStatusDetailsURL = 255
)

// CommitStatus is a result shown on a commit (ADR 0060): a GitHub check run
// or commit status, a GitLab external job.
type CommitStatus struct {
	SHA string `json:"sha"`
	// Ref is the branch the commit was pushed to: GitLab attaches the
	// status to that branch's pipeline.
	Ref   string `json:"ref,omitempty"`
	Name  string `json:"name"`
	State string `json:"state"` // StatusSuccess or StatusFailure
	// Title is one line; providers that show a single line show it.
	Title string `json:"title"`
	// Summary is Markdown, shown where the SCM has room for it (a GitHub
	// check run's output).
	Summary string `json:"summary,omitempty"`
	// DetailsURL links to the result; empty for none.
	DetailsURL string `json:"detailsUrl,omitempty"`
	// ExternalID identifies what the status reports on (a run id), so a
	// repeat updates the same GitHub check run.
	ExternalID string `json:"externalId,omitempty"`
}

// Validate checks the fields every provider relies on.
func (s CommitStatus) Validate() error {
	switch {
	case s.SHA == "":
		return errors.New("scm: commit status needs a sha")
	case s.Name == "" || utf8.RuneCountInString(s.Name) > MaxStatusName:
		return fmt.Errorf("scm: commit status name must have 1 to %d characters", MaxStatusName)
	case s.State != StatusSuccess && s.State != StatusFailure:
		return fmt.Errorf("scm: commit status state %q must be %s or %s", s.State, StatusSuccess, StatusFailure)
	case s.Title == "" || utf8.RuneCountInString(s.Title) > MaxStatusTitle:
		return fmt.Errorf("scm: commit status title must have 1 to %d characters", MaxStatusTitle)
	case utf8.RuneCountInString(s.Summary) > MaxStatusSummary:
		return fmt.Errorf("scm: commit status summary is over %d characters", MaxStatusSummary)
	case len(s.DetailsURL) > MaxStatusDetailsURL:
		return fmt.Errorf("scm: commit status details URL is over %d characters", MaxStatusDetailsURL)
	}
	if s.DetailsURL != "" {
		u, err := url.Parse(s.DetailsURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("scm: commit status details URL %q must be an absolute http(s) URL", s.DetailsURL)
		}
	}
	return nil
}

// Provider integrates one kind of SCM.
type Provider interface {
	Info() Info
	IssueToken(ctx context.Context, repo RepoRef, scope TokenScope) (Token, error)
	// RevokeToken revokes a token IssueToken returned with a non-empty ID
	// (ADR 0070). It is idempotent: a token already revoked, expired or
	// deleted counts as revoked. ErrTokenNotHeld when only another
	// instance of the provider can revoke it.
	RevokeToken(ctx context.Context, repo RepoRef, tokenID string) error
	OpenMergeRequest(ctx context.Context, req MRRequest) (MR, error)
	CommentMergeRequest(ctx context.Context, mr MRRef, body string) error
	// CommentIssue replies on an issue or pull request by number (ADR
	// 0029); ErrNotFound when there is no such issue, ErrNotSupported for
	// providers without issues.
	CommentIssue(ctx context.Context, repo RepoRef, number, body string) error
	// GetBranchHead returns the commit a branch points at, or
	// ErrBranchNotFound.
	GetBranchHead(ctx context.Context, repo RepoRef, branch string) (string, error)
	// SetCommitStatus shows a result on a commit (ADR 0060). Setting the
	// same Name on the same SHA again replaces what the SCM shows, so a
	// repeat is safe. ErrNotSupported for providers without commit
	// statuses.
	SetCommitStatus(ctx context.Context, repo RepoRef, status CommitStatus) error
	VerifyInboundWebhook(r *http.Request) (InboundEvent, error)
}

// Errors providers return.
var (
	ErrBranchNotFound = errors.New("scm: branch not found")
	ErrNotFound       = errors.New("scm: not found")
	ErrNotSupported   = errors.New("scm: operation not supported")
	// ErrTokenNotHeld: RevokeToken needs something only the provider
	// instance that issued the token holds (GitHub revokes an
	// installation token with the token itself), and this instance is
	// another server replica or was restarted since. The token is not
	// revoked; the server tries again, so the replica that issued it can
	// (ADR 0070).
	ErrTokenNotHeld = errors.New("scm: token held by another provider instance")
	// ErrIgnoredEvent is a verified webhook that maps to no signal (for
	// example a pipeline that is still running); it is acknowledged.
	ErrIgnoredEvent = errors.New("scm: event maps to no signal")
)

// Builtins is the registry of builtin providers.
var Builtins = plugin.NewRegistry[Provider]("scm")
