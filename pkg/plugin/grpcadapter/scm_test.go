package grpcadapter_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// echoSCM answers webhooks with a fixed event after checking the request
// reached it intact; its other methods are not used here.
type echoSCM struct {
	scm.Provider
	event scm.InboundEvent
}

func (e echoSCM) Info() scm.Info { return scm.Info{Name: "echo"} }

func (e echoSCM) VerifyInboundWebhook(r *http.Request) (scm.InboundEvent, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil || string(body) != `{"x":1}` || r.Header.Get("X-Event") != "issue_comment" {
		return scm.InboundEvent{}, scm.ErrIgnoredEvent
	}
	return e.event, nil
}

// An inbound event, issue included, crosses the plugin boundary whole.
func TestSCMWebhookCrossesTheBoundary(t *testing.T) {
	want := scm.InboundEvent{DeliveryID: "d-1", Issue: &scm.IssueEvent{Kind: scm.IssueCommented, Sender: "alice",
		SenderIsBot: true, Number: "12", Title: "T", Body: "B", URL: "https://x/12", Author: "carol",
		Labels: []string{"bug"}, Comment: "/bloomery run feature"}}
	labeled := scm.InboundEvent{DeliveryID: "d-2", Issue: &scm.IssueEvent{Kind: scm.IssueLabeled, Sender: "alice", Number: "12",
		Labels: []string{"bug", "bloomery", "ui"}, AddedLabels: []string{"bloomery", "ui"}}}
	signal := scm.InboundEvent{Signal: scm.SignalPipelineSucceeded, Branch: "b", MergedMR: "3",
		Payload: map[string]any{"sha": "abc"}}
	for name, ev := range map[string]scm.InboundEvent{"issue": want, "labeled": labeled, "signal": signal} {
		t.Run(name, func(t *testing.T) {
			p := grpcadapter.Connect(t, func(context.Context, plugin.Config, plugin.Host) (scm.Provider, error) {
				return echoSCM{event: ev}, nil
			}, nil)
			r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/hooks/echo/p", strings.NewReader(`{"x":1}`))
			r.Header.Set("X-Event", "issue_comment")
			got, err := p.VerifyInboundWebhook(r)
			require.NoError(t, err)
			require.Equal(t, ev, got)
		})
	}
}

// statusSCM records the commit status it is given, or answers err.
type statusSCM struct {
	scm.Provider
	got *scm.CommitStatus
	err error
}

func (s statusSCM) Info() scm.Info { return scm.Info{Name: "status"} }

func (s statusSCM) SetCommitStatus(_ context.Context, repo scm.RepoRef, st scm.CommitStatus) error {
	if repo.URL != "https://example.com/acme/app.git" {
		return scm.ErrNotFound
	}
	*s.got = st
	return s.err
}

// ADR 0060: a commit status crosses the plugin boundary whole, and a
// provider without commit statuses still answers ErrNotSupported.
func TestSCMCommitStatusCrossesTheBoundary(t *testing.T) {
	want := scm.CommitStatus{SHA: strings.Repeat("a", 40), Ref: "bloomery/run-1", Name: "bloomery/evidence",
		State: scm.StatusFailure, Title: "Evidence did not verify", Summary: "**no**", DetailsURL: "https://b.example.com/runs/1",
		ExternalID: "run-1"}
	repo := scm.RepoRef{Provider: "status", URL: "https://example.com/acme/app.git"}
	var got scm.CommitStatus
	p := grpcadapter.Connect(t, func(context.Context, plugin.Config, plugin.Host) (scm.Provider, error) {
		return statusSCM{got: &got}, nil
	}, nil)
	require.NoError(t, p.SetCommitStatus(t.Context(), repo, want))
	require.Equal(t, want, got)

	unsupported := grpcadapter.Connect(t, func(context.Context, plugin.Config, plugin.Host) (scm.Provider, error) {
		return statusSCM{got: &got, err: scm.ErrNotSupported}, nil
	}, nil)
	require.ErrorIs(t, unsupported.SetCommitStatus(t.Context(), repo, want), scm.ErrNotSupported)
}
