package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/schedule"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Events and outcomes of schedule slots (ADR 0036).
const (
	EventScheduleSkipped  = "dev.bloomery.schedule.skipped"
	EventScheduleRejected = "dev.bloomery.schedule.rejected"

	OutcomeStarted  = "started"
	OutcomeSkipped  = "skipped"
	OutcomeRejected = "rejected"
)

// DefaultScheduleTick is how often the scheduler looks for due slots.
const DefaultScheduleTick = 30 * time.Second

// errSlotTaken rolls back a run whose slot another replica claimed first.
var errSlotTaken = errors.New("schedule slot already claimed")

// Scheduler starts the runs of project schedules (ADR 0036). Several
// replicas may run it: a slot is claimed in the transaction that starts
// its run, so it starts at most once.
type Scheduler struct {
	svc  *Service
	tick time.Duration
	log  *slog.Logger
	// now decides which slots are due.
	now func() time.Time
}

// NewScheduler returns a scheduler ticking every tick
// (DefaultScheduleTick when zero).
func NewScheduler(svc *Service, tick time.Duration, log *slog.Logger) *Scheduler {
	if tick <= 0 {
		tick = DefaultScheduleTick
	}
	return &Scheduler{svc: svc, tick: tick, log: log, now: svc.now}
}

// Run fires due slots until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(s.tick)
	defer t.Stop()
	for {
		if _, err := s.Step(ctx); err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "schedules", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step fires the latest due slot of every schedule and returns how many
// slots this replica claimed. A failure in one project does not stop the
// others.
func (s *Scheduler) Step(ctx context.Context) (int, error) {
	projects, err := s.svc.store.Queries().ListScheduledProjects(ctx)
	if err != nil {
		return 0, fmt.Errorf("list scheduled projects: %w", err)
	}
	claimed := 0
	var errs []error
	for _, p := range projects {
		n, err := s.project(ctx, scheduledProject(p))
		claimed += n
		if err != nil {
			errs = append(errs, fmt.Errorf("project %s: %w", p.Name, err))
		}
	}
	return claimed, errors.Join(errs...)
}

// scheduled is a project with schedules and the revision that set them.
type scheduled struct {
	id        pgtype.UUID
	name      string
	spec      []byte
	owner     string
	revisedAt time.Time
}

func scheduledProject(p db.ListScheduledProjectsRow) scheduled {
	return scheduled{id: p.ID, name: p.Name, spec: p.Spec, owner: p.CreatedBy, revisedAt: p.RevisedAt.Time}
}

func (s *Scheduler) project(ctx context.Context, p scheduled) (int, error) {
	var spec api.ProjectSpec
	if err := json.Unmarshal(p.spec, &spec); err != nil {
		return 0, fmt.Errorf("decode spec: %w", err)
	}
	last, err := lastFires(ctx, s.svc.store.Queries(), p.id)
	if err != nil {
		return 0, err
	}
	now := s.now()
	claimed := 0
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(spec.Schedules)) {
		sc := spec.Schedules[name]
		cron, err := schedule.Parse(sc.Cron, sc.Timezone)
		if err != nil {
			s.log.WarnContext(ctx, "invalid schedule", "project", p.name, "schedule", name, "error", err)
			continue // admission rejects these; a stored one predates a rule change
		}
		from := p.revisedAt
		if f, ok := last[name]; ok {
			from = f.Slot.Time
		}
		slot, due := cron.Latest(from, now)
		if !due {
			continue
		}
		ok, err := s.fire(ctx, p, name, sc, slot)
		if err != nil {
			errs = append(errs, fmt.Errorf("schedule %s: %w", name, err))
		}
		if ok {
			claimed++
		}
	}
	return claimed, errors.Join(errs...)
}

func lastFires(ctx context.Context, q *db.Queries, project pgtype.UUID) (map[string]db.LastScheduleFiresRow, error) {
	rows, err := q.LastScheduleFires(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("load schedule fires: %w", err)
	}
	out := make(map[string]db.LastScheduleFiresRow, len(rows))
	for _, r := range rows {
		out[r.Schedule] = r
	}
	return out, nil
}

// fire claims slot and starts its run, or records why it did not. It
// returns false when another replica claimed the slot first.
func (s *Scheduler) fire(ctx context.Context, p scheduled, name string, sc api.Schedule, slot time.Time) (bool, error) {
	log := s.log.With("project", p.name, "schedule", name, "slot", slot)
	prev, err := s.svc.store.Queries().LastStartedScheduleRun(ctx, db.LastStartedScheduleRunParams{ProjectID: p.id, Schedule: name})
	switch {
	case err == nil && !terminal(prev.Status):
		prevID := audit.UUIDString(prev.RunID)
		log.InfoContext(ctx, "schedule slot skipped: previous run still going", "run_id", prevID)
		return s.record(ctx, p, name, slot, OutcomeSkipped, fmt.Sprintf("run %s of the previous slot is still %s", prevID, prev.Status))
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return false, fmt.Errorf("load previous run: %w", err)
	}
	claim := func(ctx context.Context, q *db.Queries, runID pgtype.UUID) error {
		n, err := q.ClaimScheduleSlot(ctx, db.ClaimScheduleSlotParams{ProjectID: p.id, Schedule: name,
			Slot: pgtype.Timestamptz{Time: slot, Valid: true}, Outcome: OutcomeStarted, RunID: runID,
			Now: pgtype.Timestamptz{Time: s.svc.now(), Valid: true}})
		if err != nil {
			return fmt.Errorf("claim slot: %w", err)
		}
		if n == 0 {
			return errSlotTaken
		}
		return nil
	}
	runID, err := s.svc.startRun(ctx, p.owner, "", p.name, sc.Workflow, sc.Inputs, startHooks{source: api.RunSourceSchedule, schedule: name, created: claim})
	var rej *resource.AdmissionError
	switch {
	case errors.Is(err, errSlotTaken):
		return false, nil
	case errors.As(err, &rej), errors.Is(err, resource.ErrNotFound):
		log.WarnContext(ctx, "schedule slot rejected", "owner", p.owner, "error", err)
		return s.record(ctx, p, name, slot, OutcomeRejected, err.Error())
	case err != nil:
		return false, err // transient: the slot stays unclaimed and is retried next tick
	}
	log.InfoContext(ctx, "scheduled run started", "run_id", audit.UUIDString(runID), "workflow", sc.Workflow, "owner", p.owner)
	return true, nil
}

// record claims slot without a run, audited and evented.
func (s *Scheduler) record(ctx context.Context, p scheduled, name string, slot time.Time, outcome, detail string) (bool, error) {
	claimed := false
	err := s.svc.store.InTx(ctx, func(q *db.Queries) error {
		now := s.svc.now()
		n, err := q.ClaimScheduleSlot(ctx, db.ClaimScheduleSlotParams{ProjectID: p.id, Schedule: name,
			Slot: pgtype.Timestamptz{Time: slot, Valid: true}, Outcome: outcome, Detail: detail,
			Now: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return fmt.Errorf("claim slot: %w", err)
		}
		if n == 0 {
			return nil
		}
		claimed = true
		org, err := q.GetLiveOrganization(ctx)
		if err != nil {
			return fmt.Errorf("load organization: %w", err)
		}
		target := "project/" + p.name + "/schedule/" + name
		data := map[string]any{"project": p.name, "schedule": name, "slot": slot.UTC().Format(time.RFC3339), "owner": p.owner, "detail": detail}
		raw, err := json.Marshal(data)
		if err != nil {
			return fmt.Errorf("encode audit data: %w", err)
		}
		action, event := "schedule.skip", EventScheduleSkipped
		if outcome == OutcomeRejected {
			action, event = "schedule.reject", EventScheduleRejected
		}
		if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: "server", Action: action, Target: target, Data: raw}); err != nil {
			return err
		}
		return outbox.Enqueue(ctx, q, outbox.Event{Type: event, Subject: target, Data: data, Time: now})
	})
	return claimed, err
}

// terminal reports whether a run status is final.
func terminal(status string) bool {
	return status == string(engine.RunSucceeded) || status == string(engine.RunFailed) || status == string(engine.RunCanceled)
}

// ScheduleView is a project schedule with its owner and slots.
type ScheduleView struct {
	Name     string
	Schedule api.Schedule
	Owner    string
	// Next is the next slot after now (zero if the expression is invalid).
	Next time.Time
	// Last is the latest claimed slot; nil if none.
	Last *db.LastScheduleFiresRow
}

// ListSchedules returns a project's schedules (ADR 0036). Whoever may read
// the project's runs may read them.
func (s *Service) ListSchedules(ctx context.Context, actor, project string) ([]ScheduleView, error) {
	if project == "" {
		return nil, reject("run", resource.ReasonInvalid, "project", "project is required")
	}
	if err := s.authorize(ctx, actor, authz.ActionRunRead, project, ""); err != nil {
		return nil, err
	}
	q := s.store.Queries()
	row, err := q.GetScheduledProject(ctx, project)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, reject("project/"+project, resource.ReasonReferenceNotFound, "project", "project %s does not exist", project)
	}
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	var spec api.ProjectSpec
	if err := json.Unmarshal(row.Spec, &spec); err != nil {
		return nil, fmt.Errorf("decode project: %w", err)
	}
	last, err := lastFires(ctx, q, row.ID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]ScheduleView, 0, len(spec.Schedules))
	for _, name := range slices.Sorted(maps.Keys(spec.Schedules)) {
		v := ScheduleView{Name: name, Schedule: spec.Schedules[name], Owner: row.CreatedBy}
		if cron, err := schedule.Parse(v.Schedule.Cron, v.Schedule.Timezone); err == nil {
			v.Next = cron.Next(now)
		}
		if f, ok := last[name]; ok {
			v.Last = &f
		}
		out = append(out, v)
	}
	return out, nil
}
