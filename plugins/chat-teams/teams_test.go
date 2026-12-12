package teams_test

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	teams "github.com/duongbinh2k1/bloomery/plugins/chat-teams"
	"github.com/duongbinh2k1/bloomery/plugins/chat-teams/teamstest"
)

const (
	target = "http://bloomery.test/chat/teams"
	tenant = "72f988bf-86f1-41af-91ab-2d7cd011db47"
	user   = "7faf8ab2-3d56-4244-b585-20c8a42ed2b8"
	chanID = "19:general@thread.tacv2"
)

func setup(t *testing.T) (*teams.Provider, *teamstest.Server) {
	t.Setenv("T_TEAMS_PASSWORD", "app-secret")
	fake := teamstest.New("app-1", "app-secret", tenant, chanID)
	t.Cleanup(fake.Close)
	var c teams.Config
	require.NoError(t, plugin.Config(fake.Config("T_TEAMS_PASSWORD")).Decode(&c))
	p, err := teams.New(t.Context(), c, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

var approval = chat.Approval{Ref: chat.ApprovalRef{RunID: "run-1", NodeKey: "review", Visit: 1}, Project: "core", Workflow: "wf",
	Title: "review", TriggeredBy: "alice", Role: "reviewer", Needed: 1, State: chat.StateWaiting}

func TestNewChecksConfig(t *testing.T) {
	t.Setenv("T_EMPTY", "")
	_, err := teams.New(t.Context(), teams.Config{TenantID: tenant}, plugin.Host{})
	require.ErrorContains(t, err, "appID and tenantID are required")
	_, err = teams.New(t.Context(), teams.Config{AppID: "a", TenantID: tenant, AppPasswordEnv: "T_EMPTY"}, plugin.Host{})
	require.ErrorContains(t, err, "environment variable T_EMPTY: secret is not set")
	t.Setenv("T_PW", "x")
	_, err = teams.New(t.Context(), teams.Config{AppID: "a", TenantID: tenant, AppPasswordEnv: "T_PW", ServiceURL: "ftp://x"}, plugin.Host{})
	require.ErrorContains(t, err, "serviceURL")
}

// TestVerify mutates one property of an otherwise valid token or
// activity at a time; each must be refused.
func TestVerify(t *testing.T) {
	p, fake := setup(t)
	activity := func() map[string]any {
		a := fake.Activity("message", user)
		a["text"] = "help"
		return a
	}
	_, err := p.ReadInbound(t.Context(), teamstest.Request(target, activity(), fake.Sign(fake.Claims())))
	require.NoError(t, err, "a valid token passes")

	tokens := map[string]func(c *teamstest.Claims){
		"issuer":       func(c *teamstest.Claims) { c.Issuer = "https://sts.windows.net/" + tenant + "/" },
		"audience":     func(c *teamstest.Claims) { c.Audience = "another-app" },
		"expired":      func(c *teamstest.Claims) { c.Expiry = time.Now().Add(-time.Minute) },
		"not yet":      func(c *teamstest.Claims) { c.NotBefore = time.Now().Add(time.Hour) },
		"serviceurl":   func(c *teamstest.Claims) { c.ServiceURL = "https://evil.example/" },
		"no svc claim": func(c *teamstest.Claims) { c.ServiceURL = "" },
	}
	for name, mutate := range tokens {
		t.Run(name, func(t *testing.T) {
			c := fake.Claims()
			mutate(&c)
			_, err := p.ReadInbound(t.Context(), teamstest.Request(target, activity(), fake.Sign(c)))
			require.ErrorIs(t, err, chat.ErrUnauthenticated)
		})
	}
	t.Run("signature", func(t *testing.T) {
		_, err := p.ReadInbound(t.Context(), teamstest.Request(target, activity(), fake.Forge(fake.Claims())))
		require.ErrorIs(t, err, chat.ErrUnauthenticated)
	})
	t.Run("no serviceurl anywhere", func(t *testing.T) {
		c, a := fake.Claims(), activity()
		c.ServiceURL, a["serviceUrl"] = "", ""
		_, err := p.ReadInbound(t.Context(), teamstest.Request(target, a, fake.Sign(c)))
		require.ErrorIs(t, err, chat.ErrUnauthenticated)
	})
	t.Run("no token", func(t *testing.T) {
		_, err := p.ReadInbound(t.Context(), teamstest.Request(target, activity(), ""))
		require.ErrorIs(t, err, chat.ErrUnauthenticated)
	})
	activities := map[string]func(a map[string]any){
		"channel":    func(a map[string]any) { a["channelId"] = "slack" },
		"tenant":     func(a map[string]any) { a["channelData"] = map[string]any{"tenant": map[string]any{"id": "other"}} },
		"serviceUrl": func(a map[string]any) { a["serviceUrl"] = "https://evil.example/" },
	}
	for name, mutate := range activities {
		t.Run(name, func(t *testing.T) {
			a := activity()
			mutate(a)
			_, err := p.ReadInbound(t.Context(), teamstest.Request(target, a, fake.Sign(fake.Claims())))
			require.ErrorIs(t, err, chat.ErrUnauthenticated)
		})
	}
}

func TestMessages(t *testing.T) {
	p, fake := setup(t)
	for text, want := range map[string]chat.Interaction{
		"<at>Bloomery</at> link ABC":          {Kind: chat.KindLink, Code: "ABC"},
		"/bloomery link ABC":                  {Kind: chat.KindLink, Code: "ABC"},
		"<at>Bloomery</at>":                   {Kind: chat.KindHelp},
		"<at>Bloomery</at> link":              {Kind: chat.KindHelp},
		"<at>Bloomery</at> link ABC and more": {Kind: chat.KindHelp},
	} {
		in, err := p.ReadInbound(t.Context(), fake.Say(target, user, text))
		require.NoError(t, err, text)
		require.Equal(t, want.Kind, in.Kind, text)
		require.Equal(t, want.Code, in.Code, text)
		require.Equal(t, user, in.Sender, "the Entra object id")
	}

	act := fake.Activity("message", "")
	act["from"] = map[string]any{"id": "29:x"}
	_, err := p.ReadInbound(t.Context(), teamstest.Request(target, act, fake.Sign(fake.Claims())))
	require.ErrorContains(t, err, "aadObjectId")

	act = fake.Activity("conversationUpdate", user)
	_, err = p.ReadInbound(t.Context(), teamstest.Request(target, act, fake.Sign(fake.Claims())))
	require.ErrorIs(t, err, chat.ErrIgnored)
}

func TestReplyToMessage(t *testing.T) {
	p, fake := setup(t)
	in, err := p.ReadInbound(t.Context(), fake.Say(target, user, "link ABC"))
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "Linked."})
	require.Equal(t, 200, rec.Code)
	require.Equal(t, []string{"Linked."}, fake.Replies("19:general@thread.tacv2;messageid=1"))
}

func TestReplyStaysOnTheConnector(t *testing.T) {
	p, fake := setup(t)
	other := teamstest.New("app-1", "app-secret", tenant)
	defer other.Close()
	act := fake.Activity("message", user)
	act["text"], act["serviceUrl"] = "link ABC", other.ServiceURL()
	c := fake.Claims()
	c.ServiceURL = other.ServiceURL()
	in, err := p.ReadInbound(t.Context(), teamstest.Request(target, act, fake.Sign(c)))
	require.NoError(t, err)
	p.WriteReply(t.Context(), httptest.NewRecorder(), in, chat.Reply{Text: "Linked."})
	require.Empty(t, other.Replies("19:general@thread.tacv2;messageid=1"), "the bot's token goes only to the configured connector")
	require.Zero(t, other.Tokens())
}

func TestKeysRefresh(t *testing.T) {
	p, fake := setup(t)
	now := time.Now()
	teams.SetNow(p, func() time.Time { return now })
	say := func() error { // a token valid at the provider's clock
		c := fake.Claims()
		c.Expiry, c.NotBefore = now.Add(time.Hour), now.Add(-time.Minute)
		a := fake.Activity("message", user)
		a["text"] = "help"
		_, err := p.ReadInbound(t.Context(), teamstest.Request(target, a, fake.Sign(c)))
		return err
	}
	require.NoError(t, say())
	fake.SetOpenIDDown(true)
	now = now.Add(25 * time.Hour)
	require.NoError(t, say(), "a failed refresh keeps the previous keys")
	fake.SetOpenIDDown(false)
	now = now.Add(10 * time.Minute)
	require.NoError(t, say())

	fresh, fake2 := setup(t)
	fake2.SetOpenIDDown(true)
	_, err := fresh.ReadInbound(t.Context(), fake2.Say(target, user, "help"))
	require.ErrorContains(t, err, "OpenID metadata: HTTP 503")
}

func TestInvokeReply(t *testing.T) {
	p, _ := setup(t)
	in := chat.Interaction{Kind: chat.KindApprove, Reply: map[string]string{"via": "invoke"}}
	rec := httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "Approved."})
	require.Equal(t, 200, rec.Code)
	require.JSONEq(t, `{"statusCode":200,"type":"application/vnd.microsoft.activity.message","value":"Approved."}`, rec.Body.String())

	rec = httptest.NewRecorder()
	p.WriteReply(t.Context(), rec, in, chat.Reply{Text: "You are not a reviewer", Failed: true})
	require.Equal(t, 200, rec.Code)
	require.JSONEq(t, `{"statusCode":400,"type":"application/vnd.microsoft.error","value":{"code":"BadRequest","message":"You are not a reviewer"}}`, rec.Body.String())
}

// TestCardDecisions maps each button of a card to the decision it asks
// for, with the comment of its own form.
func TestCardDecisions(t *testing.T) {
	p, fake := setup(t)
	a := approval
	_, err := p.Post(t.Context(), chanID, a)
	require.NoError(t, err)
	a.CommentRequired = true
	_, err = p.Post(t.Context(), chanID, a)
	require.NoError(t, err)
	plain, commented := fake.Messages()[0].Card, fake.Messages()[1].Card

	approve, top, ok := teamstest.Action(plain, "bloomery.approve")
	require.True(t, ok)
	require.True(t, top, "a plain approval is one click")
	_, ok = teamstest.Input(plain, "approveComment")
	require.False(t, ok)

	_, top, ok = teamstest.Action(commented, "bloomery.approve")
	require.True(t, ok)
	require.False(t, top, "an approval that needs a comment opens a form")
	in, ok := teamstest.Input(commented, "approveComment")
	require.True(t, ok)
	require.Equal(t, true, in["isRequired"])

	reject, top, ok := teamstest.Action(plain, "bloomery.reject")
	require.True(t, ok)
	require.False(t, top, "a rejection always opens a form")
	in, ok = teamstest.Input(plain, "rejectComment")
	require.True(t, ok)
	require.Equal(t, true, in["isRequired"])

	both := map[string]string{"approveComment": "checked", "rejectComment": "broken"}
	got, err := p.ReadInbound(t.Context(), fake.Execute(target, user, approve, both))
	require.NoError(t, err)
	require.Equal(t, chat.Interaction{Kind: chat.KindApprove, Sender: user, Ref: a.Ref, Comment: "checked",
		Reply: map[string]string{"via": "invoke"}}, got)
	got, err = p.ReadInbound(t.Context(), fake.Execute(target, user, reject, both))
	require.NoError(t, err)
	require.Equal(t, chat.KindReject, got.Kind)
	require.Equal(t, "broken", got.Comment)
	require.Equal(t, a.Ref, got.Ref)

	other := map[string]any{"type": "Action.Execute", "verb": "something.else", "data": approve["data"]}
	_, err = p.ReadInbound(t.Context(), fake.Execute(target, user, other, nil))
	require.ErrorIs(t, err, chat.ErrIgnored)
	noRef := map[string]any{"type": "Action.Execute", "verb": "bloomery.approve", "data": map[string]any{}}
	_, err = p.ReadInbound(t.Context(), fake.Execute(target, user, noRef, nil))
	require.ErrorContains(t, err, "no approval")
}

func TestRender(t *testing.T) {
	p, fake := setup(t)
	a := approval
	a.Title = "review <at>everyone</at> [x](https://evil.example)"
	a.Mentions = []string{"u-1", "u-2"}
	a.FormOnly, a.URL = true, "https://b.example/runs/run-1"
	ref, err := p.Post(t.Context(), chanID, a)
	require.NoError(t, err)
	m := fake.Messages()[0]
	text := teamstest.AllText(m.Card)
	require.NotContains(t, text, "<at>everyone</at>", "user text cannot mention")
	require.Contains(t, text, "<at>approver 1</at> <at>approver 2</at>")
	raw, _ := json.Marshal(m.Card)
	require.Contains(t, string(raw), `"mentioned":{"id":"u-2","name":"approver 2"}`)
	require.Contains(t, text, "has a form")
	_, _, ok := teamstest.Action(m.Card, "bloomery.approve")
	require.False(t, ok, "a form is filled in the UI")
	require.Contains(t, m.Summary, "Approval needed")

	a.FormOnly, a.State = false, chat.StateRejected
	a.Decisions = []chat.Decision{{User: "bob", Decision: "reject", Comment: "no\n<at>x</at> good"}}
	require.NoError(t, p.Update(t.Context(), ref, a))
	m = fake.Messages()[0]
	text = teamstest.AllText(m.Card)
	require.Contains(t, text, "Rejected")
	require.Contains(t, text, "❌ bob: no good")
	require.NotContains(t, text, "approver 1", "no mentions once decided")
	_, _, ok = teamstest.Action(m.Card, "bloomery.reject")
	require.False(t, ok, "no buttons once decided")
	require.Equal(t, 1, m.Updates)
	require.Equal(t, 1, fake.Tokens(), "the access token is reused")

	_, err = p.Post(t.Context(), "19:gone@thread.tacv2", a)
	require.ErrorIs(t, err, chat.ErrNotFound)
}
