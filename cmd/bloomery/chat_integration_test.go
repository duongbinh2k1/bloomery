//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/plugins/chat-slack/slacktest"
)

// ADR 0037 end to end: an approver links their Slack id with a CLI code,
// the server posts the waiting review to the project's channel, a
// rejection through the modal sends the run back, a click on the stale
// message decides nothing, and an approval on the new one moves the run on.
func TestChatApprovalsE2E(t *testing.T) {
	t.Setenv("E2E_SLACK_TOKEN", "xoxb-e2e")
	t.Setenv("E2E_SLACK_SECRET", "e2e-secret")
	fake := slacktest.New("xoxb-e2e", "e2e-secret", "C1")
	t.Cleanup(fake.Close)
	server, users := startServerWith(t, func(sc *serveConfig) {
		sc.PublicURL = "https://bloomery.example.com"
		sc.Chat = map[string]map[string]any{"slack": {"apiURL": fake.APIURL(),
			"botTokenEnv": "E2E_SLACK_TOKEN", "signingSecretEnv": "E2E_SLACK_SECRET"}}
		sc.ChatPoll = 20 * time.Millisecond
	})
	r := runner{t: t, server: server, users: users}
	raw, err := os.ReadFile("../../examples/getting-started.yaml")
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "getting-started.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(string(raw), "  owners: [alice]\n",
		"  owners: [alice]\n  chat: {provider: slack, channel: C1}\n", 1)), 0o600))
	r.must("admin", "apply", "-f", file)

	target := server + "/chat/slack"
	send := func(req *http.Request) (int, string) {
		t.Helper()
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, slacktest.Read(resp)
	}
	code, body := send(fake.Command(target, "U_BOB", ""))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "identity link slack --login U_BOB")
	out := r.must("bob", "identity", "link", "slack", "--login", "U_BOB")
	_, linkCode, ok := strings.Cut(out, "/bloomery link ")
	require.True(t, ok, out)
	code, body = send(fake.Command(target, "U_BOB", "link "+strings.TrimSpace(linkCode)))
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "Linked to bob")

	forged := fake.Command(target, "U_BOB", "")
	forged.Header.Set("X-Slack-Signature", "v0=00")
	code, _ = send(forged)
	require.Equal(t, http.StatusUnauthorized, code)

	id := r.start("alice")
	r.waitFor(id, "review", waitingReview(1))
	var first slacktest.Message
	require.Eventually(t, func() bool {
		m := fake.Messages()
		if len(m) == 1 {
			first = m[0]
		}
		return len(m) == 1
	}, 20*time.Second, 20*time.Millisecond)
	require.Contains(t, slacktest.AllText(first), "<@U_BOB>")

	reject, ok := slacktest.Button(first, "bloomery.reject")
	require.True(t, ok)
	code, _ = send(fake.Click(target, "U_BOB", "bloomery.reject", reject, "reject"))
	require.Equal(t, http.StatusOK, code)
	views := fake.Views()
	require.Len(t, views, 1, "reject opens the comment modal")
	code, body = send(fake.Submit(target, "U_BOB", views[0], "release notes are missing"))
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, body, "the modal closes")
	require.Equal(t, []string{"Rejected review (visit 1) as bob."}, fake.Responses("reject"))

	v := r.waitFor(id, "review again", waitingReview(2))
	require.Contains(t, feedbackOf(v), "release notes are missing")
	var second slacktest.Message
	require.Eventually(t, func() bool {
		m := fake.Messages()
		if len(m) == 2 && strings.Contains(slacktest.AllText(m[0]), "Rejected") {
			second = m[1]
			return true
		}
		return false
	}, 20*time.Second, 20*time.Millisecond, "the first message shows the rejection, the new visit gets its own")
	require.Contains(t, slacktest.AllText(second), "review (visit 2)")

	stale, _ := json.Marshal(map[string]any{"run": id, "node": "review", "visit": 1})
	code, _ = send(fake.Click(target, "U_BOB", "bloomery.approve", string(stale), "stale"))
	require.Equal(t, http.StatusOK, code)
	require.Len(t, fake.Responses("stale"), 1)
	require.Contains(t, fake.Responses("stale")[0], "visit 1 of review is over")

	approve, ok := slacktest.Button(second, "bloomery.approve")
	require.True(t, ok)
	code, _ = send(fake.Click(target, "U_BOB", "bloomery.approve", approve, "approve"))
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []string{"Approved review (visit 2) as bob."}, fake.Responses("approve"))
	r.waitFor(id, "deploy", func(v runView) bool { return v.node("deploy", 1) == "waiting_signal" })

	code, _ = send(fake.Signed(server+"/chat/teams", url.Values{}, time.Now()))
	require.Equal(t, http.StatusNotFound, code)
}

func feedbackOf(v runView) string {
	var b strings.Builder
	for _, n := range v.Nodes {
		b.WriteString(n.Feedback)
	}
	return b.String()
}
