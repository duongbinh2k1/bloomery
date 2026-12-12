// Package chat defines the chat Provider plugin interface: approval
// requests posted where people work, decided by a click (ADR 0037,
// DESIGN §23).
package chat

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

// ApprovalRef names the visit of a human node an approval request is
// about. A decision is only taken for that visit.
type ApprovalRef struct {
	RunID   string `json:"run"`
	NodeKey string `json:"node"`
	Visit   int    `json:"visit"`
}

// Approval states.
const (
	StateWaiting  = "waiting"
	StateApproved = "approved"
	StateRejected = "rejected"
	// StateClosed is a visit that stopped waiting without a decision: the
	// run was canceled or failed.
	StateClosed = "closed"
)

// Decision is one person's recorded decision.
type Decision struct {
	User     string
	Decision string // approve or reject
	Comment  string
}

// Approval is what a message shows. Providers render it; they must not
// lose Ref, which comes back in interactions.
type Approval struct {
	Ref      ApprovalRef
	Project  string
	Workflow string
	// Title is a one-line description, such as "review (visit 2)".
	Title string
	// TriggeredBy started the run; they cannot approve it when separation
	// of duties applies.
	TriggeredBy string
	// Role is the job role that may approve, Needed how many must.
	Role     string
	Needed   int
	Approved int
	// Decisions recorded so far, oldest first.
	Decisions []Decision
	State     string
	// Mentions are provider user ids of the people who may approve.
	Mentions []string
	// URL opens the run in the UI; empty when the server has no publicURL.
	URL string
	// FormOnly is true when the node has a form: the provider shows no
	// decision buttons, only the URL.
	FormOnly bool
	// CommentRequired is true when an approval needs a comment (policy
	// approval.commentRequired, ADR 0059): the provider asks for one before
	// approving, as it does for a rejection.
	CommentRequired bool
}

// MessageRef identifies a posted message.
type MessageRef struct {
	Channel string `json:"channel"`
	ID      string `json:"id"`
}

// Interaction kinds.
const (
	KindApprove = "approve"
	KindReject  = "reject"
	// KindLink carries a code from `bloomery identity link` (ADR 0029).
	KindLink = "link"
	// KindHelp asks how to use the integration; the reply should tell the
	// sender their provider user id.
	KindHelp = "help"
)

// Interaction is what a person asked for in a verified callback.
type Interaction struct {
	Kind string
	// Sender is the provider's id of the person, as verified by the provider.
	Sender string
	// Ref is set for approve and reject.
	Ref ApprovalRef
	// Comment is required for reject, and for approve when the approval
	// asked for one (Approval.CommentRequired).
	Comment string
	// Code is set for link.
	Code string
	// Reply carries provider state WriteReply needs (a response URL, the
	// kind of callback); the core passes it back untouched.
	Reply map[string]string
}

// Reply is the outcome to tell the sender, privately.
type Reply struct {
	Text string
	// Failed marks Text as an error; a provider may show it next to the
	// input that caused it (a rejection comment).
	Failed bool
}

// Errors.
var (
	// ErrHandled means ReadInbound answered the request itself (for
	// example it opened a dialog); the caller answers 200 with no body.
	ErrHandled = errors.New("chat: handled by the provider")
	// ErrIgnored is a valid callback that asks for nothing.
	ErrIgnored = errors.New("chat: ignored")
	// ErrUnauthenticated is a callback that fails verification.
	ErrUnauthenticated = errors.New("chat: request not authenticated")
	// ErrNotFound is an unknown channel or message.
	ErrNotFound = errors.New("chat: not found")
)

// Provider posts approval requests and reads the people's answers.
type Provider interface {
	Info() Info
	// Post sends a new message for a to channel.
	Post(ctx context.Context, channel string, a Approval) (MessageRef, error)
	// Update replaces a message's content.
	Update(ctx context.Context, ref MessageRef, a Approval) error
	// ReadInbound verifies a callback and returns the interaction. It
	// returns ErrUnauthenticated for a forged or stale request, ErrIgnored
	// or ErrHandled when there is nothing for the core to do.
	ReadInbound(ctx context.Context, r *http.Request) (Interaction, error)
	// WriteReply answers the request that produced in.
	WriteReply(ctx context.Context, w http.ResponseWriter, in Interaction, reply Reply)
}

// Builtins is the registry of builtin chat providers.
var Builtins = plugin.NewRegistry[Provider]("chat")
