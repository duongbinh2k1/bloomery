package slack_test

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	slack "github.com/duongbinh2k1/bloomery/plugins/chat-slack"
	"github.com/duongbinh2k1/bloomery/plugins/chat-slack/slacktest"
)

const target = "http://bloomery.test/chat/slack"

func setup(t *testing.T) (*slack.Provider, *slacktest.Server) {
	t.Setenv("T_SLACK_TOKEN", "xoxb-test")
	t.Setenv("T_SLACK_SECRET", "secret")
	fake := slacktest.New("xoxb-test", "secret", "C1")
	t.Cleanup(fake.Close)
	p, err := slack.New(t.Context(), slack.Config{APIURL: fake.APIURL(), BotTokenEnv: "T_SLACK_TOKEN", SigningSecretEnv: "T_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func TestNewNeedsSecrets(t *testing.T) {
	t.Setenv("T_EMPTY", "")
	_, err := slack.New(t.Context(), slack.Config{BotTokenEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "environment variable T_EMPTY: secret is not set")
	_, err = slack.New(t.Context(), slack.Config{APIURL: "ftp://x"}, plugin.Host{})
	require.ErrorContains(t, err, "apiURL")
}

func TestVerify(t *testing.T) {
	p, fake := setup(t)
	form := url.Values{"command": {"/bloomery"}, "user_id": {"U1"}}
	_, err := p.ReadInbound(t.Context(), fake.Signed(target, form, time.Now()))
	require.NoError(t, err)

	tampered := fake.Signed(target, form, time.Now())
	tampered.Header.Set("X-Slack-Signature", "v0="+strings.Repeat("0", 64))
	_, err = p.ReadInbound(t.Context(), tampered)
	require.ErrorIs(t, err, chat.ErrUnauthenticated)

	for _, at := range []time.Time{time.Now().Add(-6 * time.Minute), time.Now().Add(6 * time.Minute)} {
		_, err = p.ReadInbound(t.Context(), fake.Signed(target, form, at))
		require.ErrorIs(t, err, chat.ErrUnauthenticated)
	}
	other := slacktest.New("xoxb-test", "another-secret")
	defer other.Close()
	_, err = p.ReadInbound(t.Context(), other.Signed(target, form, time.Now()))
	require.ErrorIs(t, err, chat.ErrUnauthenticated)
}

func TestCommands(t *testing.T) {
	p, fake := setup(t)
	in, err := p.ReadInbound(t.Context(), fake.Command(target, "U1", ""))
	require.NoError(t, err)
	require.Equal(t, chat.KindHelp, in.Kind)
	in, err = p.ReadInbound(t.Context(), fake.Command(target, "U1", "LINK abc"))
	require.NoError(t, err)
	require.Equal(t, chat.KindLink, in.Kind)
	require.Equal(t, "abc", in.Code)

	rec := httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "Linked."})
	require.JSONEq(t, `{"response_type":"ephemeral","text":"Linked."}`, rec.Body.String())
}

func TestOpenRunIsIgnored(t *testing.T) {
	p, fake := setup(t)
	_, err := p.ReadInbound(t.Context(), fake.Click(target, "U1", "bloomery.open", "", "r"))
	require.ErrorIs(t, err, chat.ErrIgnored)
}

func TestRender(t *testing.T) {
	p, fake := setup(t)
	a := chat.Approval{Ref: chat.ApprovalRef{RunID: "run-1", NodeKey: "review", Visit: 1}, Project: "core", Workflow: "wf",
		Title: "review <@channel>", TriggeredBy: "alice", Role: "reviewer", Needed: 1, State: chat.StateWaiting,
		Mentions: []string{"u42"}, FormOnly: true, URL: "https://b.example/runs/run-1"}
	ref, err := p.Post(t.Context(), "C1", a)
	require.NoError(t, err)
	m := fake.Messages()[0]
	text := slacktest.AllText(m)
	require.Contains(t, text, "review &lt;@channel&gt;", "user text cannot mention or link")
	require.Contains(t, text, "<@U42>")
	require.Contains(t, text, "has a form")
	_, ok := slacktest.Button(m, "bloomery.approve")
	require.False(t, ok, "a form is filled in the UI")

	a.FormOnly, a.State = false, chat.StateRejected
	a.Decisions = []chat.Decision{{User: "bob", Decision: "reject", Comment: "no <!here>"}}
	require.NoError(t, p.Update(t.Context(), ref, a))
	m = fake.Messages()[0]
	text = slacktest.AllText(m)
	require.Contains(t, text, "Rejected")
	require.Contains(t, text, "no &lt;!here&gt;")
	require.NotContains(t, text, "<@U42>", "no mentions once decided")
	_, ok = slacktest.Button(m, "bloomery.reject")
	require.False(t, ok, "no buttons once decided")
	require.Equal(t, 1, m.Updates)
}

func TestReplyGoesToResponseURL(t *testing.T) {
	p, fake := setup(t)
	in := chat.Interaction{Kind: chat.KindApprove, Reply: map[string]string{"via": "action", "responseURL": fake.ResponseURL("x")}}
	rec := httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "Approved."})
	require.Equal(t, 200, rec.Code)
	require.Equal(t, []string{"Approved."}, fake.Responses("x"))

	in.Reply["via"] = "view"
	rec = httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "You are not a reviewer", Failed: true})
	require.JSONEq(t, `{"response_action":"errors","errors":{"comment":"You are not a reviewer"}}`, rec.Body.String())
}
