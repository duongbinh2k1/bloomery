//go:build integration

package runs

import (
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/identity"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	slack "github.com/duongbinh2k1/bloomery/plugins/chat-slack"
	"github.com/duongbinh2k1/bloomery/plugins/chat-slack/slacktest"
)

// chatProject re-applies project p with spec.chat.
func (f fx) chatProject(t *testing.T, channel string) {
	t.Helper()
	obj, err := api.Parse(map[string]any{"apiVersion": api.APIVersion, "kind": api.KindProject,
		"metadata": map[string]any{"name": "p", "scope": "unit/dev"},
		"spec": map[string]any{
			"repo": map[string]any{"provider": "local", "url": "./x"}, "owners": []any{"owner"}, "members": []any{"mia"},
			"jobRoles": map[string]any{"Lead": []any{"lea", "lou"}, "Dev": []any{"dan"}},
			"packs":    []any{map[string]any{"name": "review-pack", "version": "^1.0.0", "roleMapping": map[string]any{"Reviewer": "Lead"}}},
			"chat":     map[string]any{"provider": "slack", "channel": channel},
		}})
	require.NoError(t, err)
	_, err = f.res.Apply(t.Context(), "bootstrap", obj, false)
	require.NoError(t, err)
}

func (f fx) link(t *testing.T, ids *identity.Service, user, member string) {
	t.Helper()
	c, err := ids.CreateCode(t.Context(), user, "slack", member)
	require.NoError(t, err)
	r := f.svc.HandleChat(t.Context(), "slack", chat.Interaction{Kind: chat.KindLink, Sender: member, Code: c.Code})
	require.False(t, r.Failed, r.Text)
	require.Contains(t, r.Text, "Linked to "+user)
}

func (f fx) chatRow(t *testing.T, runID string) db.ChatMessage {
	t.Helper()
	rows, err := f.st.Queries().ListRunChatMessages(t.Context(), mustUUID(runID))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0]
}

// ADR 0037: a waiting visit is posted once to the project's channel,
// mentioning the linked people who may still decide; decisions from chat
// go through the same checks as the API, only for the visit shown; the
// message follows the node until it stops waiting.
func TestChatApprovals(t *testing.T) {
	t.Setenv("T_SLACK_TOKEN", "xoxb-test")
	t.Setenv("T_SLACK_SECRET", "secret")
	fake := slacktest.New("xoxb-test", "secret", "C1")
	t.Cleanup(fake.Close)
	sp, err := slack.New(t.Context(), slack.Config{APIURL: fake.APIURL(), BotTokenEnv: "T_SLACK_TOKEN", SigningSecretEnv: "T_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)

	f := setup(t)
	ctx := t.Context()
	log := slog.New(slog.DiscardHandler)
	ids := identity.New(f.st, f.svc.authz)
	WithIssueTriggers(ids, "https://bloomery.example", log)(f.svc)
	WithChat(func(name string) (chat.Provider, error) { return sp, nil })(f.svc)
	notifier := NewChatNotifier(f.svc, 0, log)

	// Without spec.chat nothing is posted.
	v, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	quiet := v.State.Run.ID
	f.settle(t)
	found, err := notifier.Step(ctx)
	require.NoError(t, err)
	require.False(t, found)

	f.chatProject(t, "C1")
	f.link(t, ids, "lou", "U_LOU")
	f.link(t, ids, "lea", "U_LEA")
	f.events(t) // drop earlier events

	// The run started before spec.chat is posted too: config is read when posting.
	found, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)
	found, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.False(t, found, "posted once")
	msgs := fake.Messages()
	require.Len(t, msgs, 1)
	text := slacktest.AllText(msgs[0])
	require.Contains(t, text, "0 of 2 approvals from *Lead*")
	require.Contains(t, text, "<@U_LOU>")
	require.NotContains(t, text, "<@U_LEA>", "lea triggered the run: separation of duties")
	raw, err := json.Marshal(msgs[0].Blocks)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"url":"https://bloomery.example/runs/`+quiet+`"`)
	require.Contains(t, f.events(t), EventApprovalPosted)
	value, ok := slacktest.Button(msgs[0], "bloomery.approve")
	require.True(t, ok)
	var ref chat.ApprovalRef
	require.NoError(t, json.Unmarshal([]byte(value), &ref))
	require.Equal(t, chat.ApprovalRef{RunID: quiet, NodeKey: "review", Visit: 1}, ref)

	decide := func(sender, kind string, ref chat.ApprovalRef, comment string) chat.Reply {
		return f.svc.HandleChat(ctx, "slack", chat.Interaction{Kind: kind, Sender: sender, Ref: ref, Comment: comment})
	}
	r := decide("U_NOBODY", chat.KindApprove, ref, "")
	require.True(t, r.Failed)
	require.Contains(t, r.Text, "identity link slack --login U_NOBODY")
	r = decide("U_LEA", chat.KindApprove, ref, "")
	require.True(t, r.Failed)
	require.Contains(t, r.Text, "separation of duties")
	stale := ref
	stale.Visit = 2
	r = decide("U_LOU", chat.KindApprove, stale, "")
	require.True(t, r.Failed)
	require.Contains(t, r.Text, "visit 2 of review is over")
	r = decide("U_LOU", chat.KindReject, ref, " ")
	require.True(t, r.Failed, "a rejection needs a comment")
	r = decide("u_lou", chat.KindApprove, ref, "")
	require.False(t, r.Failed, r.Text)
	require.Equal(t, "Approved review (visit 1) as lou.", r.Text)

	found, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.True(t, found, "a decision makes the message due")
	m := fake.Messages()[0]
	require.Equal(t, 1, m.Updates)
	text = slacktest.AllText(m)
	require.Contains(t, text, "1 of 2 approvals")
	require.Contains(t, text, ":white_check_mark: lou")
	require.NotContains(t, text, "<@U_LOU>", "lou decided: no longer mentioned")

	_, err = f.svc.CancelRun(ctx, "owner", quiet, "not needed")
	require.NoError(t, err)
	f.settle(t)
	found, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)
	m = fake.Messages()[0]
	require.Contains(t, slacktest.AllText(m), "No longer waiting")
	_, ok = slacktest.Button(m, "bloomery.approve")
	require.False(t, ok)
	require.True(t, f.chatRow(t, quiet).Closed)
	found, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.False(t, found)

	// A rejection from chat sends the decision through the inbox.
	v, err = f.svc.StartRun(ctx, "owner", "", "p", "pair", nil)
	require.NoError(t, err)
	second := v.State.Run.ID
	f.settle(t)
	_, err = notifier.Step(ctx)
	require.NoError(t, err)
	require.Len(t, fake.Messages(), 2)
	require.Contains(t, slacktest.AllText(fake.Messages()[1]), "<@U_LEA> <@U_LOU>")
	r = decide("U_LEA", chat.KindReject, chat.ApprovalRef{RunID: second, NodeKey: "review", Visit: 1}, "needs tests")
	require.False(t, r.Failed, r.Text)
	f.settle(t)
	_, err = notifier.Step(ctx)
	require.NoError(t, err)
	text = slacktest.AllText(fake.Messages()[1])
	require.Contains(t, text, "Rejected")
	require.Contains(t, text, ":x: lea: needs tests")
}

// A channel the app cannot post to closes the row instead of retrying
// forever.
func TestChatMissingChannel(t *testing.T) {
	t.Setenv("T_SLACK_TOKEN", "xoxb-test")
	t.Setenv("T_SLACK_SECRET", "secret")
	fake := slacktest.New("xoxb-test", "secret")
	t.Cleanup(fake.Close)
	sp, err := slack.New(t.Context(), slack.Config{APIURL: fake.APIURL(), BotTokenEnv: "T_SLACK_TOKEN", SigningSecretEnv: "T_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	f := setup(t, WithChat(func(string) (chat.Provider, error) { return sp, nil }))
	ctx := t.Context()
	f.chatProject(t, "CGONE")
	v, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	notifier := NewChatNotifier(f.svc, 0, slog.New(slog.DiscardHandler))
	found, err := notifier.Step(ctx)
	require.NoError(t, err)
	require.True(t, found)
	row := f.chatRow(t, v.State.Run.ID)
	require.True(t, row.Closed)
	require.Contains(t, row.LastError, "channel_not_found")
	require.False(t, row.MessageID.Valid)
}

// A message about a run whose state cannot be read backs off instead of
// being claimed ahead of every other message (ADR 0067).
func TestChatSkipsUnreadableRun(t *testing.T) {
	t.Setenv("T_SLACK_TOKEN", "xoxb-test")
	t.Setenv("T_SLACK_SECRET", "secret")
	fake := slacktest.New("xoxb-test", "secret", "C1")
	t.Cleanup(fake.Close)
	sp, err := slack.New(t.Context(), slack.Config{APIURL: fake.APIURL(), BotTokenEnv: "T_SLACK_TOKEN", SigningSecretEnv: "T_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	f := setup(t, WithChat(func(string) (chat.Provider, error) { return sp, nil }))
	ctx := t.Context()
	f.chatProject(t, "C1")
	bad, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	good, err := f.svc.StartRun(ctx, "lea", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	f.exec(t, `UPDATE runs SET inputs = '"x"' WHERE id = $1`, bad.State.Run.ID)

	notifier := NewChatNotifier(f.svc, 0, slog.New(slog.DiscardHandler))
	for range 3 {
		_, err := notifier.Step(ctx)
		require.NoError(t, err)
	}
	require.Contains(t, f.chatRow(t, bad.State.Run.ID).LastError, engine.ErrCorruptState.Error())
	require.True(t, f.chatRow(t, good.State.Run.ID).MessageID.Valid, "the other run's message is posted")
}
