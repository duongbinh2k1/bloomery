// Package tracker is the conformance suite for tracker.Provider (ADR 0039,
// DESIGN §23.4).
package tracker

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
)

// Fixture drives the tracker behind a provider.
type Fixture struct {
	// Issue exists in Project, titled "Fix totals", with the label "bug";
	// Missing does not exist.
	Issue, Project, Missing string
	// Labeled is a signed webhook in which "alice" added "bloomery" to
	// Issue; Commented one in which "alice" commented "/bloomery run x".
	// Ignored is a signed webhook for something else; Forged a webhook
	// with a wrong signature; FromSelf a comment by the provider's own
	// account.
	Labeled, Commented, Ignored, Forged, FromSelf func(t *testing.T) *http.Request
	// Comments and Links are what the issue shows.
	Comments func(t *testing.T) []string
	Links    func(t *testing.T) []tracker.Link
	// Status is Issue's status. Issue starts in "To Do"; its workflow
	// lets it move to "In Progress" and from there to "In Review", whose
	// transition the tracker refuses (it asks for a field). No status
	// named "Nowhere" can be reached.
	Status func(t *testing.T) string
}

// Run checks p against the provider contract.
func Run(t *testing.T, p tracker.Provider, fx Fixture) {
	t.Helper()
	ctx := t.Context()
	require.NotEmpty(t, p.Info().Name)

	ev, err := p.ReadInbound(ctx, fx.Labeled(t))
	require.NoError(t, err)
	require.Equal(t, tracker.KindLabeled, ev.Kind)
	require.Equal(t, []string{"bloomery"}, ev.AddedLabels)
	require.Equal(t, "alice", ev.Sender)
	require.False(t, ev.SenderIsBot)
	require.NotEmpty(t, ev.DeliveryID)
	require.Equal(t, fx.Issue, ev.Issue.Key)
	require.Equal(t, fx.Project, ev.Issue.Project)
	require.Equal(t, "Fix totals", ev.Issue.Title)
	require.Contains(t, ev.Issue.Labels, "bug")
	require.NotEmpty(t, ev.Issue.URL)

	ev, err = p.ReadInbound(ctx, fx.Commented(t))
	require.NoError(t, err)
	require.Equal(t, tracker.KindCommented, ev.Kind)
	require.Equal(t, "/bloomery run x", ev.Comment)
	require.Equal(t, "Fix totals", ev.Issue.Title, "the issue is complete for comments too")

	ev, err = p.ReadInbound(ctx, fx.FromSelf(t))
	require.NoError(t, err)
	require.True(t, ev.SenderIsBot, "the provider's own comments are a bot's")

	_, err = p.ReadInbound(ctx, fx.Ignored(t))
	require.ErrorIs(t, err, tracker.ErrIgnoredEvent)
	_, err = p.ReadInbound(ctx, fx.Forged(t))
	require.ErrorIs(t, err, tracker.ErrUnauthenticated)

	require.NoError(t, p.Comment(ctx, tracker.IssueRef{Key: fx.Issue}, "Started `fix` for alice."))
	require.Len(t, fx.Comments(t), 1)
	require.ErrorIs(t, p.Comment(ctx, tracker.IssueRef{Key: fx.Missing}, "x"), tracker.ErrNotFound)

	link := tracker.Link{ID: "bloomery:run:1", URL: "https://bloomery.example.com/runs/1", Title: "fix: running"}
	require.NoError(t, p.Link(ctx, tracker.IssueRef{Key: fx.Issue}, link))
	link.Title, link.Resolved = "fix: succeeded", true
	require.NoError(t, p.Link(ctx, tracker.IssueRef{Key: fx.Issue}, link))
	links := fx.Links(t)
	require.Len(t, links, 1, "a link with the same id is updated, not added")
	require.Equal(t, "fix: succeeded", links[0].Title)
	require.True(t, links[0].Resolved)

	issue := tracker.IssueRef{Key: fx.Issue}
	require.Equal(t, "To Do", fx.Status(t))
	require.NoError(t, p.Transition(ctx, issue, "in progress"), "statuses are compared case-insensitively")
	require.Equal(t, "In Progress", fx.Status(t))
	require.NoError(t, p.Transition(ctx, issue, "In Progress"), "an issue already in the status is left as it is")
	require.ErrorIs(t, p.Transition(ctx, issue, "Nowhere"), tracker.ErrNoTransition)
	require.ErrorIs(t, p.Transition(ctx, issue, "In Review"), tracker.ErrNoTransition, "a refused transition")
	require.Equal(t, "In Progress", fx.Status(t))
	require.ErrorIs(t, p.Transition(ctx, tracker.IssueRef{Key: fx.Missing}, "Done"), tracker.ErrNotFound)
}
