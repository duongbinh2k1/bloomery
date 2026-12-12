// Package tracker defines the issue tracker Provider plugin interface:
// runs started from tickets, and tickets that show their runs (ADR 0039,
// DESIGN §23).
package tracker

import (
	"context"
	"errors"
	"net/http"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// Info describes a provider.
type Info struct {
	Name string `json:"name"`
}

// Event kinds: the same as scm issue events (ADR 0029).
const (
	// KindLabeled: labels were added to an issue.
	KindLabeled = "labeled"
	// KindCommented: a comment was posted on an issue.
	KindCommented = "commented"
)

// IssueRef names an issue.
type IssueRef struct {
	// Key is the tracker's issue key, such as BILL-123.
	Key string
}

// Issue is an issue as it is when the event is read.
type Issue struct {
	Key string
	// Project is the tracker project the issue belongs to (Jira: BILL).
	Project string
	Title   string
	// Body is the description, as the tracker stores it.
	Body string
	URL  string
	// Author is the id of whoever reported the issue.
	Author string
	Labels []string
}

// Event is something a person did on an issue. Sender is authentic: the
// webhook was verified.
type Event struct {
	// DeliveryID is the tracker's id for the delivery, stable across its
	// retries; the server handles each id once.
	DeliveryID string
	Kind       string // KindLabeled or KindCommented
	// Sender is the tracker's id for the person (Jira Cloud: account id;
	// Data Center: user name).
	Sender string
	// SenderIsBot is true for apps and for the provider's own account;
	// the core ignores their events.
	SenderIsBot bool
	// AddedLabels are the labels added (KindLabeled).
	AddedLabels []string
	// Comment is the comment's text (KindCommented).
	Comment string
	Issue   Issue
}

// Link is a link shown on an issue. Posting a link with the same ID
// again updates it.
type Link struct {
	ID       string
	URL      string
	Title    string
	Summary  string
	Resolved bool
}

// Errors providers return.
var (
	// ErrIgnoredEvent is a verified webhook that is not an issue event
	// Bloomery handles.
	ErrIgnoredEvent = errors.New("tracker: event ignored")
	// ErrUnauthenticated is a webhook whose signature does not verify.
	ErrUnauthenticated = errors.New("tracker: request not authenticated")
	// ErrNotFound is an issue that does not exist or cannot be seen.
	ErrNotFound = errors.New("tracker: not found")
	// ErrNoTransition is an issue that cannot move to a status: no
	// transition from its current status reaches it, or the tracker
	// refused the move (a required field, a missing permission). Trying
	// again does not help.
	ErrNoTransition = errors.New("tracker: no transition to that status")
)

// Provider integrates one issue tracker.
type Provider interface {
	Info() Info
	// ReadInbound verifies a webhook and returns what a person did on an
	// issue.
	ReadInbound(ctx context.Context, r *http.Request) (Event, error)
	// Comment posts body on the issue. Body is Markdown limited to
	// inline code and links; providers render it in their own markup.
	Comment(ctx context.Context, issue IssueRef, body string) error
	// Link adds or updates a link on the issue, keyed by Link.ID.
	Link(ctx context.Context, issue IssueRef, l Link) error
	// Transition moves the issue to the status named status (compared
	// case-insensitively) through a transition its workflow allows from
	// where it is now (ADR 0064). An issue already in that status is left
	// as it is. ErrNoTransition when it cannot move there.
	Transition(ctx context.Context, issue IssueRef, status string) error
}

// Builtins is the registry of builtin providers.
var Builtins = plugin.NewRegistry[Provider]("tracker")
