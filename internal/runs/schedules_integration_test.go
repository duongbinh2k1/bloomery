//go:build integration

package runs

import (
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// scheduleOther re-applies project "other" as user with members and
// schedules.
func (f fx) scheduleOther(t *testing.T, user string, members []string, schedules map[string]api.Schedule) error {
	t.Helper()
	spec, err := json.Marshal(api.ProjectSpec{Repo: api.RepoRef{Provider: "local", URL: "./y"}, Members: members,
		Schedules: schedules})
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(spec, &m))
	obj, err := api.Parse(map[string]any{"apiVersion": api.APIVersion, "kind": api.KindProject,
		"metadata": map[string]any{"name": "other", "scope": "unit/dev"}, "spec": m})
	require.NoError(t, err)
	_, err = f.res.Apply(t.Context(), user, obj, false)
	return err
}

func (f fx) events(t *testing.T) []string {
	t.Helper()
	var out []string
	require.NoError(t, f.st.InTx(t.Context(), func(q *db.Queries) error {
		rows, err := q.ClaimOutbox(t.Context(), 1000)
		for _, r := range rows {
			out = append(out, r.EventType)
		}
		return err
	}))
	return out
}

// ADR 0036: a slot starts one run, as the project's author, across
// replicas; a slot whose previous run still goes is skipped; a broken
// schedule is recorded as rejected.
func TestSchedules(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	schedules := map[string]api.Schedule{
		"hourly": {Workflow: "w", Cron: "@hourly"},
		"broken": {Workflow: "missing", Cron: "0 * * * *", Timezone: "Asia/Ho_Chi_Minh"},
	}
	err := f.scheduleOther(t, "bootstrap", []string{"olga"}, schedules)
	require.ErrorContains(t, err, "bootstrap is not a member", "an admin outside the project could not start the runs")
	require.NoError(t, f.scheduleOther(t, "bootstrap", []string{"olga", "bootstrap"}, schedules))
	var mu sync.Mutex
	now := time.Now().UTC()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	log := slog.New(slog.DiscardHandler)
	sched := NewScheduler(f.svc, 0, log)
	sched.now = clock // the scheduler's clock picks slots; runs are stamped with the real time
	n, err := sched.Step(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "no slot since the project was applied")

	advance(now.Truncate(time.Hour).Add(time.Hour + 30*time.Second).Sub(now)) // just past the next full hour
	// Two replicas tick at once: each slot is claimed once.
	other := NewScheduler(f.svc, 0, log)
	other.now = clock
	var wg sync.WaitGroup
	counts := make([]int, 2)
	for i, s := range []*Scheduler{sched, other} {
		wg.Go(func() {
			c, err := s.Step(ctx)
			require.NoError(t, err)
			counts[i] = c
		})
	}
	wg.Wait()
	require.Equal(t, 2, counts[0]+counts[1], "hourly started and broken rejected, once each")

	list, err := f.svc.ListSchedules(ctx, "olga", "other")
	require.NoError(t, err)
	require.Len(t, list, 2)
	broken, hourly := list[0], list[1]
	require.Equal(t, "bootstrap", hourly.Owner, "runs belong to who applied the project")
	require.Equal(t, OutcomeStarted, hourly.Last.Outcome, hourly.Last.Detail)
	require.NotEmpty(t, hourly.Last.RunStatus, "the started run's status")
	require.Equal(t, OutcomeRejected, broken.Last.Outcome)
	require.Contains(t, broken.Last.Detail, "missing")
	require.Empty(t, broken.Last.RunStatus, "a rejected slot has no run")
	require.True(t, hourly.Next.After(time.Now()) && hourly.Next.Equal(hourly.Next.Truncate(time.Hour)), "the next full hour")
	runID := audit.UUIDString(hourly.Last.RunID)
	v, err := f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Equal(t, "bootstrap", v.Row.TriggeredBy)
	snap, err := engine.DecodeSnapshot(v.Row.Snapshot)
	require.NoError(t, err)
	require.Equal(t, api.RunSourceSchedule, snap.Source, "ADR 0041")
	require.Empty(t, snap.UntrustedInputs)
	require.Contains(t, f.events(t), EventScheduleRejected)

	n, err = sched.Step(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a fired slot does not fire again")

	advance(time.Hour) // the first run still waits for its signal
	_, err = sched.Step(ctx)
	require.NoError(t, err)
	list, err = f.svc.ListSchedules(ctx, "olga", "other")
	require.NoError(t, err)
	require.Equal(t, OutcomeSkipped, list[1].Last.Outcome)
	require.Contains(t, list[1].Last.Detail, runID)
	require.Empty(t, list[1].Last.RunStatus, "a skipped slot has no run")
	require.Contains(t, f.events(t), EventScheduleSkipped)

	_, err = f.svc.SendSignal(ctx, "olga", "", runID, "go", nil)
	require.NoError(t, err)
	f.settle(t)
	done, err := f.svc.GetRun(ctx, "olga", runID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", done.Row.Status)
	advance(5 * time.Hour) // an outage: only the latest missed slot runs
	_, err = sched.Step(ctx)
	require.NoError(t, err)
	list, err = f.svc.ListSchedules(ctx, "olga", "other")
	require.NoError(t, err)
	require.Equal(t, OutcomeStarted, list[1].Last.Outcome)
	require.Equal(t, now.Truncate(time.Hour), list[1].Last.Slot.Time.UTC())
	require.NotEqual(t, runID, audit.UUIDString(list[1].Last.RunID))
	latest, err := f.svc.GetRun(ctx, "olga", audit.UUIDString(list[1].Last.RunID))
	require.NoError(t, err)
	require.Equal(t, latest.Row.Status, list[1].Last.RunStatus, "the started run's current status")

	_, err = f.svc.ListSchedules(ctx, "mia", "other")
	require.Equal(t, resource.ReasonForbidden, code(err), "only those who may read the project's runs")
}
