package chat

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/chat"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	"github.com/duongbinh2k1/bloomery/plugins/chat-slack/slacktest"
	"github.com/duongbinh2k1/bloomery/plugins/chat-teams/teamstest"
)

func TestSlack(t *testing.T) {
	t.Setenv("CONFORMANCE_SLACK_TOKEN", "xoxb-test")
	t.Setenv("CONFORMANCE_SLACK_SECRET", "signing-secret")
	fake := slacktest.New("xoxb-test", "signing-secret", "C1")
	t.Cleanup(fake.Close)
	p, err := chat.Builtins.New(t.Context(), "slack", plugin.Config{"apiURL": fake.APIURL(),
		"botTokenEnv": "CONFORMANCE_SLACK_TOKEN", "signingSecretEnv": "CONFORMANCE_SLACK_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	const target = "http://bloomery.test/chat/slack"
	message := func(t *testing.T, ref chat.MessageRef) slacktest.Message {
		for _, m := range fake.Messages() {
			if m.Channel == ref.Channel && m.TS == ref.ID {
				return m
			}
		}
		t.Fatalf("message %v not posted", ref)
		return slacktest.Message{}
	}
	// viaModal clicks action, which opens a modal for the comment, and
	// submits it.
	viaModal := func(t *testing.T, p chat.Provider, m slacktest.Message, sender, action, comment string) *http.Request {
		v, ok := slacktest.Button(m, action)
		require.True(t, ok)
		_, err := p.ReadInbound(t.Context(), fake.Click(target, sender, action, v, action))
		require.ErrorIs(t, err, chat.ErrHandled, "%s opens a modal for the comment", action)
		views := fake.Views()
		require.NotEmpty(t, views)
		return fake.Submit(target, sender, views[len(views)-1], comment)
	}
	Run(t, p, Fixture{
		Channel: "C1",
		Approve: func(t *testing.T, msg chat.MessageRef, sender string) *http.Request {
			v, ok := slacktest.Button(message(t, msg), "bloomery.approve")
			require.True(t, ok)
			return fake.Click(target, sender, "bloomery.approve", v, "approve")
		},
		ApproveWithComment: func(t *testing.T, p chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request {
			m := message(t, msg)
			_, ok := slacktest.Button(m, "bloomery.approve")
			require.False(t, ok, "approving without a comment is not offered")
			return viaModal(t, p, m, sender, "bloomery.approve-comment", comment)
		},
		Reject: func(t *testing.T, p chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request {
			return viaModal(t, p, message(t, msg), sender, "bloomery.reject", comment)
		},
		Link: func(t *testing.T, sender, code string) *http.Request {
			return fake.Command(target, sender, "link "+code)
		},
		Forged: func(t *testing.T) *http.Request {
			req := fake.Signed(target, url.Values{"command": {"/bloomery"}, "user_id": {"U1"}}, time.Now().Add(-10*time.Minute))
			return req // stale timestamp
		},
	})
}

func TestTeams(t *testing.T) {
	t.Setenv("CONFORMANCE_TEAMS_PASSWORD", "app-secret")
	fake := teamstest.New("app-1", "app-secret", "72f988bf-86f1-41af-91ab-2d7cd011db47", "19:c1@thread.tacv2")
	t.Cleanup(fake.Close)
	p, err := chat.Builtins.New(t.Context(), "teams", plugin.Config(fake.Config("CONFORMANCE_TEAMS_PASSWORD")), plugin.Host{})
	require.NoError(t, err)
	const target = "http://bloomery.test/chat/teams"
	card := func(t *testing.T, ref chat.MessageRef) map[string]any {
		for _, m := range fake.Messages() {
			if m.Conversation == ref.Channel && m.ActivityID == ref.ID {
				return m.Card
			}
		}
		t.Fatalf("message %v not posted", ref)
		return nil
	}
	// viaForm presses the Action.Execute with verb inside the form an
	// Action.ShowCard opens, with comment typed into input.
	viaForm := func(t *testing.T, msg chat.MessageRef, sender, verb, input, comment string) *http.Request {
		c := card(t, msg)
		action, top, ok := teamstest.Action(c, verb)
		require.True(t, ok)
		require.False(t, top, "%s asks for a comment first", verb)
		_, ok = teamstest.Input(c, input)
		require.True(t, ok)
		return fake.Execute(target, sender, action, map[string]string{input: comment})
	}
	Run(t, p, Fixture{
		Channel: "19:c1@thread.tacv2",
		Approve: func(t *testing.T, msg chat.MessageRef, sender string) *http.Request {
			action, top, ok := teamstest.Action(card(t, msg), "bloomery.approve")
			require.True(t, ok)
			require.True(t, top)
			return fake.Execute(target, sender, action, nil)
		},
		ApproveWithComment: func(t *testing.T, _ chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request {
			return viaForm(t, msg, sender, "bloomery.approve", "approveComment", comment)
		},
		Reject: func(t *testing.T, _ chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request {
			return viaForm(t, msg, sender, "bloomery.reject", "rejectComment", comment)
		},
		Link: func(t *testing.T, sender, code string) *http.Request {
			return fake.Say(target, sender, "<at>Bloomery</at> link "+code)
		},
		Forged: func(t *testing.T) *http.Request {
			c := fake.Claims()
			c.Audience = "another-bot"
			return teamstest.Request(target, fake.Activity("message", "u1"), fake.Sign(c))
		},
	})
}
