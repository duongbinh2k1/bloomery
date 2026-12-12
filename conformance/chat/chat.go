// Package chat is the conformance suite for chat.Provider (ADR 0037,
// DESIGN §23.4).
package chat

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
)

// Fixture drives a provider's fake service. Requests are callbacks as the
// service would send them to the server.
type Fixture struct {
	// Channel exists; "no-such-channel" must not.
	Channel string
	// Approve is sender clicking approve on the posted message.
	Approve func(t *testing.T, msg chat.MessageRef, sender string) *http.Request
	// ApproveWithComment is sender approving with comment a message whose
	// approval has CommentRequired; the fixture walks any intermediate
	// steps (a dialog) through p.
	ApproveWithComment func(t *testing.T, p chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request
	// Reject is sender rejecting with comment; the fixture walks any
	// intermediate steps (a dialog) through p.
	Reject func(t *testing.T, p chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request
	// Link is sender asking to link with code.
	Link func(t *testing.T, sender, code string) *http.Request
	// Forged is a callback that fails verification.
	Forged func(t *testing.T) *http.Request
}

// Run checks p against the provider contract.
func Run(t *testing.T, p chat.Provider, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, p.Info().Name)

	a := chat.Approval{Ref: chat.ApprovalRef{RunID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", NodeKey: "review", Visit: 2},
		Project: "core", Workflow: "feature", Title: "review (visit 2)", TriggeredBy: "alice",
		Role: "reviewer", Needed: 2, State: chat.StateWaiting, Mentions: []string{"u123"}, URL: "https://bloomery.example/runs/x"}
	msg, err := p.Post(ctx, fx.Channel, a)
	require.NoError(t, err)
	require.NotEmpty(t, msg.ID)
	_, err = p.Post(ctx, "no-such-channel", a)
	require.ErrorIs(t, err, chat.ErrNotFound)

	in, err := p.ReadInbound(ctx, fx.Approve(t, msg, "U123"))
	require.NoError(t, err)
	require.Equal(t, chat.KindApprove, in.Kind)
	require.Equal(t, a.Ref, in.Ref, "the approval comes back with its visit")
	require.Equal(t, "U123", in.Sender)
	rec := httptest.NewRecorder()
	p.WriteReply(ctx, rec, in, chat.Reply{Text: "Approved."})
	require.Equal(t, http.StatusOK, rec.Code)

	in, err = p.ReadInbound(ctx, fx.Reject(t, p, msg, "U123", "needs tests"))
	require.NoError(t, err)
	require.Equal(t, chat.KindReject, in.Kind)
	require.Equal(t, a.Ref, in.Ref)
	require.Equal(t, "needs tests", in.Comment)
	rec = httptest.NewRecorder()
	p.WriteReply(ctx, rec, in, chat.Reply{Text: "not allowed", Failed: true})
	require.Equal(t, http.StatusOK, rec.Code)

	commented := a
	commented.CommentRequired = true
	cmsg, err := p.Post(ctx, fx.Channel, commented)
	require.NoError(t, err)
	in, err = p.ReadInbound(ctx, fx.ApproveWithComment(t, p, cmsg, "U123", "ran the tests"))
	require.NoError(t, err)
	require.Equal(t, chat.KindApprove, in.Kind)
	require.Equal(t, a.Ref, in.Ref)
	require.Equal(t, "ran the tests", in.Comment, "an approval that needs a comment carries it")

	in, err = p.ReadInbound(ctx, fx.Link(t, "U123", "ABCDEF"))
	require.NoError(t, err)
	require.Equal(t, chat.KindLink, in.Kind)
	require.Equal(t, "ABCDEF", in.Code)
	require.Equal(t, "U123", in.Sender)

	_, err = p.ReadInbound(ctx, fx.Forged(t))
	require.ErrorIs(t, err, chat.ErrUnauthenticated)

	a.State, a.Approved = chat.StateApproved, 2
	a.Decisions = []chat.Decision{{User: "bob", Decision: "approve"}, {User: "carol", Decision: "approve", Comment: "ok"}}
	require.NoError(t, p.Update(ctx, msg, a))
	require.ErrorIs(t, p.Update(ctx, chat.MessageRef{Channel: fx.Channel, ID: "0"}, a), chat.ErrNotFound)
}
