package jira_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	jira "github.com/duongbinh2k1/bloomery/plugins/tracker-jira"
	"github.com/duongbinh2k1/bloomery/plugins/tracker-jira/jiratest"
)

func TestWikiFromMarkdown(t *testing.T) {
	require.Equal(t, "Started {{fix-bug}} for *alice*: [run 1|https://b.example/runs/1].",
		jira.WikiFromMarkdown("Started `fix-bug` for **alice**: [run 1](https://b.example/runs/1)."))
	require.Equal(t, "[not a link](javascript:x)", jira.WikiFromMarkdown("[not a link](javascript:x)"))
}

func newProvider(t *testing.T) (*jira.Provider, *jiratest.Server) {
	t.Helper()
	fake := jiratest.New("bot@example.com", "tok")
	t.Cleanup(fake.Close)
	fake.PutIssue(jiratest.Issue{Key: "BILL-7", Project: "BILL", Summary: "Fix totals", Reporter: "bob"})
	t.Setenv("T_JIRA_TOKEN", "tok")
	t.Setenv("T_JIRA_SECRET", "s")
	p, err := jira.New(t.Context(), jira.Config{URL: fake.URL, Email: "bot@example.com", TokenEnv: "T_JIRA_TOKEN", WebhookSecretEnv: "T_JIRA_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	return p, fake
}

func TestReadInbound(t *testing.T) {
	p, fake := newProvider(t)
	ctx := t.Context()

	ev, err := p.ReadInbound(ctx, fake.LabelWebhook(ctx, "s", "d", "BILL-7", "alice", []string{"a"}, []string{"a", "b", "c"}))
	require.NoError(t, err)
	require.Equal(t, []string{"b", "c"}, ev.AddedLabels, "only the labels added")
	require.Equal(t, fake.URL+"/browse/BILL-7", ev.Issue.URL)
	require.Equal(t, "bob", ev.Issue.Author)

	app := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(
		[]byte(`{"webhookEvent":"comment_created","issue":{"key":"BILL-7"},"comment":{"body":"hi","author":{"accountId":"automation","accountType":"app"}}}`)))
	app.Header.Set(jira.HeaderSignature, jira.Sign([]byte("s"), []byte(`{"webhookEvent":"comment_created","issue":{"key":"BILL-7"},"comment":{"body":"hi","author":{"accountId":"automation","accountType":"app"}}}`)))
	ev, err = p.ReadInbound(ctx, app)
	require.NoError(t, err)
	require.True(t, ev.SenderIsBot, "apps such as Jira Automation are bots")

	_, err = p.ReadInbound(ctx, fake.CommentWebhook(ctx, "", "d", "BILL-7", "alice", "x"))
	require.ErrorIs(t, err, tracker.ErrUnauthenticated, "unsigned webhooks are refused")
	_, err = p.ReadInbound(ctx, fake.CommentWebhook(ctx, "s", "d", "BILL-404", "alice", "x"))
	require.ErrorIs(t, err, tracker.ErrNotFound)
	_, err = p.ReadInbound(ctx, fake.CommentWebhook(ctx, "s", "d", "../../myself", "alice", "x"))
	require.ErrorContains(t, err, "not an issue key")
}

func TestConfig(t *testing.T) {
	t.Setenv("T_SET", "x")
	t.Setenv("T_UNSET", "")
	for _, tc := range []struct {
		name string
		cfg  jira.Config
		want string
	}{
		{"url", jira.Config{URL: "acme.atlassian.net", TokenEnv: "T_SET", WebhookSecretEnv: "T_SET"}, "http(s) URL"},
		{"token", jira.Config{URL: "https://acme.atlassian.net", TokenEnv: "T_UNSET", WebhookSecretEnv: "T_SET"}, "jira: token"},
		{"secret", jira.Config{URL: "https://acme.atlassian.net", TokenEnv: "T_SET", WebhookSecretEnv: "T_UNSET"}, "webhook secret"},
		{"timeout", jira.Config{URL: "https://acme.atlassian.net", TokenEnv: "T_SET", WebhookSecretEnv: "T_SET", Timeout: "-1s"}, "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jira.New(t.Context(), tc.cfg, plugin.Host{})
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestWrongToken(t *testing.T) {
	p, fake := newProvider(t)
	fake.Token = "rotated"
	err := p.Comment(t.Context(), tracker.IssueRef{Key: "BILL-7"}, "x")
	require.ErrorContains(t, err, "HTTP 401")
	require.NotContains(t, err.Error(), "tok", "the token never appears in errors")
}
