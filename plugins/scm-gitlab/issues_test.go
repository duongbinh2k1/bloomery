package scmgitlab

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// fixture reads a payload in GitLab's documented shape from testdata and
// applies edits to it ("a.b" paths into objects).
func fixture(t *testing.T, name string, edits map[string]any) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	for path, v := range edits {
		keys := strings.Split(path, ".")
		obj := doc
		for _, k := range keys[:len(keys)-1] {
			obj = obj[k].(map[string]any)
		}
		if v == nil {
			delete(obj, keys[len(keys)-1])
		} else {
			obj[keys[len(keys)-1]] = v
		}
	}
	out, err := json.Marshal(doc)
	require.NoError(t, err)
	return string(out)
}

func sendHook(t *testing.T, p *Provider, token, event, body string) (scm.InboundEvent, error) {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/hooks/gitlab/shop", strings.NewReader(body))
	r.Header.Set("X-Gitlab-Token", token)
	r.Header.Set("X-Gitlab-Event", event)
	r.Header.Set("X-Gitlab-Event-UUID", "uuid-1")
	return p.VerifyInboundWebhook(r)
}

// ADR 0029, ADR 0056: labels added to an issue map to one labeled event
// that names every added label; the issue's author is looked up by id.
func TestIssueHookLabelsAdded(t *testing.T) {
	p, fake := fakeProvider(t, "")
	fake.AddUser(51, "pm")
	want := scm.InboundEvent{DeliveryID: "uuid-1", Issue: &scm.IssueEvent{Kind: scm.IssueLabeled, Sender: "octocat", Number: "23",
		Title: "Add search", Body: "Users need it", URL: "https://gitlab.example.com/acme/shop/-/issues/23", Author: "pm",
		Labels: []string{"API", "Bloomery", "ui"}, AddedLabels: []string{"Bloomery", "ui"}}}
	for _, event := range []string{"Issue Hook", "Confidential Issue Hook"} {
		ev, err := sendHook(t, p, "s3cret", event, fixture(t, "issue_labels_added.json", nil))
		require.NoError(t, err, event)
		require.Equal(t, want, ev, event)
	}

	ev, err := sendHook(t, p, "s3cret", "Issue Hook", fixture(t, "issue_labels_added.json", map[string]any{"object_attributes.action": "open",
		"changes.labels": map[string]any{"previous": []any{}, "current": []any{map[string]any{"title": "Bloomery"}}}}))
	require.NoError(t, err)
	require.Equal(t, []string{"Bloomery"}, ev.Issue.AddedLabels, "an issue opened with a label adds it")

	ev, err = sendHook(t, p, "s3cret", "Issue Hook", fixture(t, "issue_labels_added.json", map[string]any{"object_attributes.author_id": 7}))
	require.NoError(t, err)
	require.Equal(t, "octocat", ev.Issue.Author, "the sender wrote the issue: no lookup")
	ev, err = sendHook(t, p, "s3cret", "Issue Hook", fixture(t, "issue_labels_added.json", map[string]any{"object_attributes.author_id": 99}))
	require.NoError(t, err)
	require.Empty(t, ev.Issue.Author, "an author GitLab no longer knows")
}

func TestNoteHookIssueComment(t *testing.T) {
	p, fake := fakeProvider(t, "")
	fake.AddUser(51, "pm")
	want := scm.InboundEvent{DeliveryID: "uuid-1", Issue: &scm.IssueEvent{Kind: scm.IssueCommented, Sender: "octocat", Number: "23",
		Title: "Add search", Body: "Users need it", URL: "https://gitlab.example.com/acme/shop/-/issues/23", Author: "pm",
		Labels: []string{"API"}, Comment: "/bloomery run triage\nplease"}}
	for _, event := range []string{"Note Hook", "Confidential Note Hook"} {
		ev, err := sendHook(t, p, "s3cret", event, fixture(t, "note_issue.json", nil))
		require.NoError(t, err, event)
		require.Equal(t, want, ev, event)
	}
	ev, err := sendHook(t, p, "s3cret", "Note Hook", fixture(t, "note_issue.json", map[string]any{"object_attributes.action": nil}))
	require.NoError(t, err, "GitLab versions without action send new comments only")
	require.Equal(t, scm.IssueCommented, ev.Issue.Kind)
}

// Events that are neither labels added to an issue nor a new comment on
// one are acknowledged and ignored.
func TestIssueAndNoteHooksIgnored(t *testing.T) {
	p, _ := fakeProvider(t, "")
	for name, tc := range map[string]struct{ event, body string }{
		"label removed":        {"Issue Hook", fixture(t, "issue_label_removed.json", nil)},
		"no label change":      {"Issue Hook", fixture(t, "issue_title_changed.json", nil)},
		"work item":            {"Issue Hook", fixture(t, "issue_labels_added.json", map[string]any{"object_kind": "work_item"})},
		"note on a hook name":  {"Issue Hook", fixture(t, "note_issue.json", nil)},
		"merge request note":   {"Note Hook", fixture(t, "note_merge_request.json", nil)},
		"noteable not issue":   {"Note Hook", fixture(t, "note_issue.json", map[string]any{"object_attributes.noteable_type": "Snippet"})},
		"not a note":           {"Note Hook", fixture(t, "note_issue.json", map[string]any{"object_kind": "issue"})},
		"edited comment":       {"Note Hook", fixture(t, "note_issue.json", map[string]any{"object_attributes.action": "update"})},
		"system note":          {"Note Hook", fixture(t, "note_issue.json", map[string]any{"object_attributes.system": true})},
		"empty comment":        {"Note Hook", fixture(t, "note_issue.json", map[string]any{"object_attributes.note": ""})},
		"issue on a note hook": {"Note Hook", fixture(t, "issue_labels_added.json", nil)},
		"emoji award":          {"Emoji Hook", `{"object_kind":"emoji"}`},
	} {
		_, err := sendHook(t, p, "s3cret", tc.event, tc.body)
		require.ErrorIs(t, err, scm.ErrIgnoredEvent, name)
	}
}

func TestIssueHooksRejected(t *testing.T) {
	p, _ := fakeProvider(t, "")
	for _, event := range []string{"Issue Hook", "Note Hook"} {
		body := fixture(t, "note_issue.json", nil)
		if event == "Issue Hook" {
			body = fixture(t, "issue_labels_added.json", nil)
		}
		_, err := sendHook(t, p, "wrong", event, body)
		require.ErrorContains(t, err, "X-Gitlab-Token does not match", event)
		require.NotErrorIs(t, err, scm.ErrIgnoredEvent)
		_, err = sendHook(t, p, "", event, body)
		require.ErrorContains(t, err, "X-Gitlab-Token does not match", "a missing token")
		_, err = sendHook(t, p, "s3cret", event, `{"object_kind":`)
		require.ErrorContains(t, err, "decode", event)
	}

	// The author cannot be looked up: the delivery fails, so GitLab retries.
	t.Setenv("T_BAD_TOKEN", "glpat-revoked")
	_, fake := fakeProvider(t, "")
	q, err := New(t.Context(), Config{URL: fake.URL, TokenEnv: "T_BAD_TOKEN", WebhookSecretEnv: "T_GITLAB_SECRET"}, plugin.Host{})
	require.NoError(t, err)
	_, err = sendHook(t, q, "s3cret", "Note Hook", fixture(t, "note_issue.json", nil))
	require.ErrorContains(t, err, "issue author 51")
	require.NotContains(t, err.Error(), "glpat-revoked")
}
