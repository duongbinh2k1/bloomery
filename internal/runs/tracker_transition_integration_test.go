//go:build integration

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/tracker"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// movingTracker records what the sync does to a ticket, in order, and
// answers each Transition with the next of errs (nil once they run out).
type movingTracker struct {
	mu    sync.Mutex
	errs  []error
	calls []string
}

func (m *movingTracker) Info() tracker.Info { return tracker.Info{Name: "jira"} }

func (m *movingTracker) ReadInbound(context.Context, *http.Request) (tracker.Event, error) {
	return tracker.Event{}, tracker.ErrIgnoredEvent
}

func (m *movingTracker) Comment(_ context.Context, issue tracker.IssueRef, _ string) error {
	m.note("comment " + issue.Key)
	return nil
}

func (m *movingTracker) Link(context.Context, tracker.IssueRef, tracker.Link) error { return nil }

func (m *movingTracker) Transition(_ context.Context, issue tracker.IssueRef, status string) error {
	m.note("move " + issue.Key + " to " + status)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.errs) == 0 {
		return nil
	}
	err := m.errs[0]
	m.errs = m.errs[1:]
	return err
}

func (m *movingTracker) note(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, s)
}

func (m *movingTracker) took() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

// transitionFixture is a run waiting for its reviewers, started from
// ticket BILL-7 with every stage mapped to a status.
type transitionFixture struct {
	fx
	tr    *movingTracker
	sync  *TrackerSync
	runID string
	clock time.Time
}

var allStages = api.TrackerTransitions{Started: "In Progress", Review: "In Review", Succeeded: "Done", Failed: "Rejected"}

func newTransitionFixture(t *testing.T, stages api.TrackerTransitions) *transitionFixture {
	t.Helper()
	f := setup(t)
	ctx := t.Context()
	tr := &movingTracker{}
	f.svc.trackers = func(name string) (tracker.Provider, error) {
		if name != "jira" {
			return nil, errors.New("unknown tracker")
		}
		return tr, nil
	}
	v, err := f.svc.StartRun(ctx, "dan", "", "p", "pair", nil)
	require.NoError(t, err)
	f.settle(t)
	raw, err := transitionsJSON(&api.ProjectTracker{Provider: "jira", Project: "BILL", Transitions: &stages})
	require.NoError(t, err)
	clock := time.Now().UTC()
	require.NoError(t, f.st.Queries().InsertTrackerIssue(ctx, db.InsertTrackerIssueParams{RunID: v.Row.ID, Provider: "jira",
		IssueKey: "BILL-7", Transitions: raw, Now: ts(clock)}))
	sy := NewTrackerSync(f.svc, time.Millisecond, slog.New(slog.DiscardHandler))
	fx := &transitionFixture{fx: f, tr: tr, sync: sy, runID: v.State.Run.ID, clock: clock}
	sy.now = func() time.Time { return fx.clock }
	return fx
}

// drain runs the sync until it finds nothing to do.
func (x *transitionFixture) drain(t *testing.T) {
	t.Helper()
	for range 10 {
		found, err := x.sync.Step(t.Context())
		require.NoError(t, err)
		if !found {
			return
		}
	}
	t.Fatal("tracker sync did not settle")
}

func (x *transitionFixture) finish(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for _, who := range []string{"lea", "lou"} {
		_, err := x.svc.Approve(ctx, who, x.runID, "review", "")
		require.NoError(t, err)
	}
	x.settle(t)
	_, err := x.svc.SendSignal(ctx, "dan", "", x.runID, "go", nil)
	require.NoError(t, err)
	x.settle(t)
}

// recorded lists the transition audit actions and events of the run.
func (x *transitionFixture) recorded(t *testing.T) (actions, events []string) {
	t.Helper()
	ctx := t.Context()
	row, err := x.st.Queries().GetRun(ctx, mustUUID(x.runID))
	require.NoError(t, err)
	logs, err := x.st.Queries().ListAudit(ctx, db.ListAuditParams{OrgID: row.OrgID, Limit: 1000})
	require.NoError(t, err)
	for _, l := range logs {
		if strings.HasPrefix(l.Action, "tracker.transition") {
			var d map[string]any
			require.NoError(t, json.Unmarshal(l.Data, &d))
			actions = append(actions, fmt.Sprintf("%s %s %s", l.Action, d["stage"], d["status"]))
		}
	}
	require.NoError(t, x.st.InTx(ctx, func(q *db.Queries) error {
		rows, err := q.ClaimOutbox(ctx, 1000)
		for _, r := range rows {
			if strings.HasPrefix(r.EventType, "dev.bloomery.tracker.transition") {
				events = append(events, r.EventType)
			}
		}
		return err
	}))
	return actions, events
}

// ADR 0064: the ticket moves once per stage, forward only, before the
// final comment, and each move is audited with its event.
func TestTrackerTransitionsFollowTheRun(t *testing.T) {
	x := newTransitionFixture(t, allStages)
	x.drain(t)
	require.Equal(t, []string{"move BILL-7 to In Progress"}, x.tr.took(), "a started run moves its ticket once")
	x.drain(t)
	require.Len(t, x.tr.took(), 1, "nothing changed, nothing moves")

	x.finish(t)
	x.drain(t)
	require.Equal(t, []string{"move BILL-7 to In Progress", "move BILL-7 to Done", "comment BILL-7"}, x.tr.took(),
		"the ticket moves before the final comment")
	actions, events := x.recorded(t)
	require.Equal(t, []string{"tracker.transition started In Progress", "tracker.transition succeeded Done"}, actions)
	require.Equal(t, []string{EventTrackerTransitioned, EventTrackerTransitioned}, events)
}

// A stage without a status moves nothing; a ticket the workflow cannot
// move is skipped, recorded, and does not hold up the final comment.
func TestTrackerTransitionSkipped(t *testing.T) {
	x := newTransitionFixture(t, api.TrackerTransitions{Succeeded: "Done"})
	x.drain(t)
	require.Empty(t, x.tr.took(), "started names no status")

	x.tr.errs = []error{fmt.Errorf("%w: BILL-7 cannot move from %q to %q", tracker.ErrNoTransition, "Blocked", "Done")}
	x.finish(t)
	x.drain(t)
	require.Equal(t, []string{"move BILL-7 to Done", "comment BILL-7"}, x.tr.took())
	actions, events := x.recorded(t)
	require.Equal(t, []string{"tracker.transition.skipped succeeded Done"}, actions)
	require.Equal(t, []string{EventTrackerTransitionSkipped}, events)
}

// A failed call is retried later, and the final comment waits for the move.
func TestTrackerTransitionRetried(t *testing.T) {
	x := newTransitionFixture(t, allStages)
	x.drain(t)
	x.tr.errs = []error{errors.New("jira: HTTP 503")}
	x.finish(t)
	found, err := x.sync.Step(t.Context())
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, []string{"move BILL-7 to In Progress", "move BILL-7 to Done"}, x.tr.took(), "no comment before the move")
	x.drain(t)
	require.Len(t, x.tr.took(), 2, "the retry waits for its backoff")

	x.clock = x.clock.Add(time.Hour)
	x.drain(t)
	require.Equal(t, []string{"move BILL-7 to In Progress", "move BILL-7 to Done", "move BILL-7 to Done", "comment BILL-7"}, x.tr.took())
	row, err := x.st.Queries().GetTrackerIssue(t.Context(), mustUUID(x.runID))
	require.NoError(t, err)
	require.Equal(t, stageSucceeded, row.ShownStage)
	require.True(t, row.Closed)
	require.Equal(t, engine.RunSucceeded, engine.RunStatus(row.ShownStatus))
}
