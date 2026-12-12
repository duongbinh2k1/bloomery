//go:build integration

package runs

import (
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	slack "github.com/duongbinh2k1/bloomery/plugins/chat-slack"
	"github.com/duongbinh2k1/bloomery/plugins/chat-slack/slacktest"
)

const attentionPolicy = `
kind: Policy
metadata: {name: attention, scope: unit/dev}
spec:
  mandatory: {approval: {minReviewSeconds: 300, commentRequired: true}}
`

// clock is a test clock the service reads: real time shifted by an
// offset, so the engine's timestamps (real time) and the service's agree
// until the test moves the clock forward.
type clock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// ADR 0059: approval.minReviewSeconds and approval.commentRequired refuse
// an approval on every path that records one (the API and Inbox, forms,
// chat buttons), with an error that says why; rejections are not held
// back. Protected-change reviews take the same path: see
// cmd/bloomery/protected_integration_test.go.
func TestReviewerAttention(t *testing.T) {
	t.Setenv("T_SLACK_TOKEN", "xoxb-test")
	t.Setenv("T_SLACK_SECRET", "secret")
	fake := slacktest.New("xoxb-test", "secret", "C1")
	t.Cleanup(fake.Close)
	sp, err := slack.New(t.Context(), slack.Config{APIURL: fake.APIURL(), BotTokenEnv: "T_SLACK_TOKEN", SigningSecretEnv: "T_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)

	f := setup(t)
	ctx := t.Context()
	c := &clock{}
	f.svc = New(f.st, f.res, f.svc.authz, c.now)
	log := slog.New(slog.DiscardHandler)
	ids := identity.New(f.st, f.svc.authz)
	WithIssueTriggers(ids, "", log)(f.svc)
	WithChat(func(string) (chat.Provider, error) { return sp, nil })(f.svc)
	applyYAML(t, f, attentionPolicy)
	f.chatProject(t, "C1")
	f.link(t, ids, "lou", "U_LOU")

	pv, err := f.svc.StartRun(ctx, "dan", "", "p", "pair", nil)
	require.NoError(t, err)
	pair := pv.State.Run.ID
	rv, err := f.svc.StartRun(ctx, "dan", "", "p", "release", nil)
	require.NoError(t, err)
	release := rv.State.Run.ID
	before := time.Now()
	f.settle(t)

	v, err := f.svc.GetRun(ctx, "lou", pair)
	require.NoError(t, err)
	review := v.State.Nodes[1]
	require.Equal(t, engine.NodeWaitingApproval, review.Status)
	require.NotNil(t, review.WaitingSince, "the engine stamps when the visit started waiting")
	require.WithinDuration(t, before, *review.WaitingSince, 5*time.Second)

	// The chat message asks for the comment before approving.
	notifier := NewChatNotifier(f.svc, 0, log)
	for {
		found, err := notifier.Step(ctx)
		require.NoError(t, err)
		if !found {
			break
		}
	}
	var buttons []string
	for _, m := range fake.Messages() { // the release form has no buttons
		for _, action := range []string{"bloomery.approve", "bloomery.approve-comment"} {
			if _, ok := slacktest.Button(m, action); ok {
				buttons = append(buttons, action)
			}
		}
	}
	require.Equal(t, []string{"bloomery.approve-comment"}, buttons, "approve opens a dialog for the comment")

	refused := func(t *testing.T, err error, field, msg string) {
		t.Helper()
		var ae *resource.AdmissionError
		require.ErrorAs(t, err, &ae)
		require.Equal(t, resource.ReasonPolicyViolation, ae.Reason)
		require.Len(t, ae.Problems, 1)
		require.Equal(t, field, ae.Problems[0].Path)
		require.Contains(t, ae.Problems[0].Message, msg)
	}
	ref := chat.ApprovalRef{RunID: pair, NodeKey: "review", Visit: 1}
	viaChat := func(kind, comment string) chat.Reply {
		return f.svc.HandleChat(ctx, "slack", chat.Interaction{Kind: kind, Sender: "U_LOU", Ref: ref, Comment: comment})
	}

	// No comment: refused on the API, forms and chat.
	_, err = f.svc.Approve(ctx, "lou", pair, "review", " ")
	refused(t, err, "comment", "policy approval.commentRequired: an approval of review needs a comment")
	_, err = f.svc.SubmitForm(ctx, "lou", release, "ask", map[string]any{"env": "prod"}, "")
	refused(t, err, "comment", "policy approval.commentRequired")
	r := viaChat(chat.KindApprove, "")
	require.True(t, r.Failed)
	require.Contains(t, r.Text, "policy approval.commentRequired")

	// With a comment but too soon.
	_, err = f.svc.Approve(ctx, "lou", pair, "review", "read the diff")
	refused(t, err, "", "policy approval.minReviewSeconds: review can be approved 300 s after it started waiting for approval")
	_, err = f.svc.SubmitForm(ctx, "lou", release, "ask", map[string]any{"env": "prod"}, "prod is ready")
	refused(t, err, "", "policy approval.minReviewSeconds")
	r = viaChat(chat.KindApprove, "read the diff")
	require.True(t, r.Failed)
	require.Contains(t, r.Text, "s from now")

	c.advance(290 * time.Second)
	_, err = f.svc.Approve(ctx, "lou", pair, "review", "read the diff")
	refused(t, err, "", "s from now")

	// A rejection is never held back.
	_, err = f.svc.Reject(ctx, "lea", pair, "review", "missing tests")
	require.NoError(t, err)

	c.advance(20 * time.Second)
	r = viaChat(chat.KindApprove, "read the diff")
	require.False(t, r.Failed, r.Text)
	_, err = f.svc.SubmitForm(ctx, "lou", release, "ask", map[string]any{"env": "prod"}, "prod is ready")
	require.NoError(t, err)

	approvals, err := f.st.Queries().ListApprovals(ctx, mustUUID(pair))
	require.NoError(t, err)
	require.Len(t, approvals, 2, "only the decisions that passed were recorded")
}
