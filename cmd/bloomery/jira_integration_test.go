//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/plugins/tracker-jira/jiratest"
)

const jiraFixtures = `
apiVersion: bloomery.dev/v1alpha1
kind: Organization
metadata: {name: acme}
spec: {admins: [admin]}
---
apiVersion: bloomery.dev/v1alpha1
kind: Unit
metadata: {name: dev, scope: org}
spec: {}
---
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: billing, scope: unit/dev}
spec:
  repo: {provider: local, url: file:///nonexistent}
  members: [admin]
  tracker:
    provider: jira
    project: BILL
    transitions: {started: In Progress, succeeded: Done}
---
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: fix-bug, scope: project/billing}
spec:
  inputs: {requirement: {type: string, required: true}}
  triggers:
    issue:
      label: bloomery
      inputs: {requirement: "${{ issue.number }} ${{ issue.title }}: ${{ issue.body }} (by ${{ issue.actor }})"}
  start: done
  nodes:
    done: {type: wait, signal: go}
`

// ADR 0039: a linked Jira account starts a run by labeling a ticket; the
// ticket links the run, and gets one comment when the run ends. ADR 0064:
// it moves to In Progress while the run goes and to Done when it succeeds.
func TestJiraTicketStartsAndFollowsRun(t *testing.T) {
	const secret = "jira-hook-secret"
	t.Setenv("IT_JIRA_TOKEN", "jira-test-token")
	t.Setenv("IT_JIRA_SECRET", secret)
	fake := jiratest.New("bot@example.com", "jira-test-token")
	t.Cleanup(fake.Close)
	fake.PutIssue(jiratest.Issue{Key: "BILL-7", Project: "BILL", Summary: "Totals are off", Description: "Off by one cent.", Reporter: "pm"})
	fake.PutIssue(jiratest.Issue{Key: "OPS-1", Project: "OPS", Summary: "Elsewhere"})
	fake.SetWorkflow(jiratest.Transition{ID: "11", Name: "Start", From: "To Do", To: "In Progress"},
		jiratest.Transition{ID: "31", Name: "Finish", From: "In Progress", To: "Done"})
	fixtures := filepath.Join(t.TempDir(), "billing.yaml")
	require.NoError(t, os.WriteFile(fixtures, []byte(jiraFixtures), 0o600))
	url, _ := startServerWith(t, func(sc *serveConfig) {
		sc.Trackers = map[string]map[string]any{"jira": {"url": fake.URL, "email": "bot@example.com",
			"tokenEnv": "IT_JIRA_TOKEN", "webhookSecretEnv": "IT_JIRA_SECRET"}}
		sc.PublicURL = "https://bloomery.example.com"
		sc.TrackerPoll = 20 * time.Millisecond
	})
	t.Setenv("BLOOMERY_SERVER", url)
	mustCLI(t, "apply", "-f", fixtures)

	send := func(r *http.Request) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/hooks/jira/billing", r.Body)
		require.NoError(t, err)
		req.Header = r.Header
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(b)
	}
	lastComment := func() string {
		c := fake.Comments("BILL-7")
		require.NotEmpty(t, c)
		return c[len(c)-1].Body
	}
	ctx := t.Context()

	code, _ := send(fake.CommentWebhook(ctx, "wrong", "d-0", "BILL-7", "712020:alice", "/bloomery run fix-bug"))
	require.Equal(t, http.StatusUnauthorized, code, "an unsigned or forged webhook is refused")

	code, body := send(fake.CommentWebhook(ctx, secret, "d-1", "BILL-7", "712020:alice", "/bloomery"))
	require.Equal(t, http.StatusAccepted, code, body)
	require.Contains(t, lastComment(), "bloomery identity link jira --login 712020:alice", "usage tells people their id")

	out := mustCLI(t, "identity", "link", "jira", "--login", "712020:alice")
	_, cmd, ok := strings.Cut(out, "/bloomery link ")
	require.True(t, ok, out)
	send(fake.CommentWebhook(ctx, secret, "d-2", "BILL-7", "712020:alice", "/bloomery link "+strings.TrimSpace(cmd)))
	require.Contains(t, lastComment(), "is now linked to Bloomery user admin")

	code, body = send(fake.LabelWebhook(ctx, secret, "d-3", "BILL-7", "712020:alice", nil, []string{"bloomery"}))
	require.Equal(t, http.StatusAccepted, code, body)
	var res struct{ Runs []string }
	require.NoError(t, json.Unmarshal([]byte(body), &res))
	require.Len(t, res.Runs, 1)
	id := res.Runs[0]
	require.Contains(t, lastComment(), "[run "+id+"|https://bloomery.example.com/runs/"+id+"]", "replies are Jira wiki markup")
	var run struct {
		TriggeredBy string         `json:"triggeredBy"`
		Inputs      map[string]any `json:"inputs"`
		Source      string         `json:"source"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustCLI(t, "run", "get", id, "-o", "json")), &run))
	require.Equal(t, "admin", run.TriggeredBy)
	require.Equal(t, "tracker", run.Source)
	require.Equal(t, "BILL-7 Totals are off: Off by one cent. (by 712020:alice)", run.Inputs["requirement"])

	_, body = send(fake.LabelWebhook(ctx, secret, "d-3", "BILL-7", "712020:alice", nil, []string{"bloomery"}))
	require.JSONEq(t, `{"duplicate":true}`, body, "Jira's retry starts nothing twice")

	require.Eventually(t, func() bool {
		l := fake.Links("BILL-7")
		return len(l) == 1 && strings.Contains(l[0].Title, "running") && !l[0].Resolved
	}, 10*time.Second, 20*time.Millisecond, "the ticket links the running run")
	require.Eventually(t, func() bool { return fake.Status("BILL-7") == "In Progress" }, 10*time.Second, 20*time.Millisecond,
		"the ticket moves to the project's started status")
	comments := len(fake.Comments("BILL-7"))

	mustCLI(t, "run", "signal", id, "go")
	require.Eventually(t, func() bool {
		l := fake.Links("BILL-7")
		return len(l) == 1 && strings.Contains(l[0].Title, "succeeded") && l[0].Resolved && len(fake.Comments("BILL-7")) == comments+1
	}, 10*time.Second, 20*time.Millisecond, "the link is resolved and one final comment is posted")
	final := lastComment()
	require.Contains(t, final, "*succeeded*")
	require.Equal(t, "Done", fake.Status("BILL-7"), "the ticket moved before the final comment")
	require.Contains(t, final, "bloomery verify bundle.json")
	time.Sleep(100 * time.Millisecond)
	require.Len(t, fake.Comments("BILL-7"), comments+1, "the final comment is posted once")

	code, body = send(fake.LabelWebhook(ctx, secret, "d-4", "OPS-1", "712020:alice", nil, []string{"bloomery"}))
	require.Equal(t, http.StatusBadRequest, code, "a ticket of another Jira project is refused")
	require.Contains(t, body, `belongs to tracker project "OPS"`)

	code, _ = send(fake.CommentWebhook(ctx, secret, "d-5", "BILL-7", fake.SelfID, "/bloomery run fix-bug"))
	require.Equal(t, http.StatusAccepted, code)
	require.Len(t, fake.Comments("BILL-7"), comments+1, "Bloomery's own comments are ignored")
}
