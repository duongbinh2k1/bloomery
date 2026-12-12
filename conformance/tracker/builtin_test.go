package tracker

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	_ "github.com/duongbinh2k1/bloomery/plugins/builtin"
	"github.com/duongbinh2k1/bloomery/plugins/tracker-jira/jiratest"
)

func TestJira(t *testing.T) {
	for _, tc := range []struct{ name, email string }{{"cloud", "bot@example.com"}, {"data center", ""}} {
		t.Run(tc.name, func(t *testing.T) {
			fake := jiratest.New(tc.email, "jira-test-token")
			t.Cleanup(fake.Close)
			fake.PutIssue(jiratest.Issue{Key: "BILL-7", Project: "BILL", Summary: "Fix totals", Description: "Totals are off.",
				Reporter: "bob", Labels: []string{"bug"}})
			fake.SetWorkflow(jiratest.Transition{ID: "11", Name: "Start work", From: "To Do", To: "In Progress"},
				jiratest.Transition{ID: "21", Name: "Ask for review", From: "In Progress", To: "In Review", Screen: true})
			t.Setenv("CONF_JIRA_TOKEN", "jira-test-token")
			t.Setenv("CONF_JIRA_SECRET", "hook-secret")
			p, err := tracker.Builtins.New(t.Context(), "jira", plugin.Config{"url": fake.URL, "email": tc.email,
				"tokenEnv": "CONF_JIRA_TOKEN", "webhookSecretEnv": "CONF_JIRA_SECRET"}, plugin.Host{})
			require.NoError(t, err)
			Run(t, p, Fixture{Issue: "BILL-7", Project: "BILL", Missing: "BILL-404",
				Labeled: func(t *testing.T) *http.Request {
					return fake.LabelWebhook(t.Context(), "hook-secret", "d-1", "BILL-7", "alice", []string{"bug"}, []string{"bug", "bloomery"})
				},
				Commented: func(t *testing.T) *http.Request {
					return fake.CommentWebhook(t.Context(), "hook-secret", "d-2", "BILL-7", "alice", "/bloomery run x")
				},
				FromSelf: func(t *testing.T) *http.Request {
					return fake.CommentWebhook(t.Context(), "hook-secret", "d-3", "BILL-7", fake.SelfID, "Started")
				},
				Ignored: func(t *testing.T) *http.Request {
					return fake.LabelWebhook(t.Context(), "hook-secret", "d-4", "BILL-7", "alice", []string{"bug"}, []string{})
				},
				Forged: func(t *testing.T) *http.Request {
					return fake.CommentWebhook(t.Context(), "wrong-secret", "d-5", "BILL-7", "alice", "/bloomery run x")
				},
				Comments: func(*testing.T) []string {
					var out []string
					for _, c := range fake.Comments("BILL-7") {
						out = append(out, c.Body)
					}
					return out
				},
				Links: func(*testing.T) []tracker.Link {
					var out []tracker.Link
					for _, l := range fake.Links("BILL-7") {
						out = append(out, tracker.Link{ID: l.GlobalID, URL: l.URL, Title: l.Title, Summary: l.Summary, Resolved: l.Resolved})
					}
					return out
				},
				Status: func(*testing.T) string { return fake.Status("BILL-7") },
			})
		})
	}
}
