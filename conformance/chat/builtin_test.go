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
	Run(t, p, Fixture{
		Channel: "C1",
		Approve: func(t *testing.T, msg chat.MessageRef, sender string) *http.Request {
			v, ok := slacktest.Button(message(t, msg), "bloomery.approve")
			require.True(t, ok)
			return fake.Click(target, sender, "bloomery.approve", v, "approve")
		},
		Reject: func(t *testing.T, p chat.Provider, msg chat.MessageRef, sender, comment string) *http.Request {
			v, ok := slacktest.Button(message(t, msg), "bloomery.reject")
			require.True(t, ok)
			_, err := p.ReadInbound(t.Context(), fake.Click(target, sender, "bloomery.reject", v, "reject"))
			require.ErrorIs(t, err, chat.ErrHandled, "reject opens a modal for the comment")
			views := fake.Views()
			require.NotEmpty(t, views)
			return fake.Submit(target, sender, views[len(views)-1], comment)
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
