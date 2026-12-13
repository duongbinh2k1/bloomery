package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Options configures the engine.
type Options struct {
	// Workers is the number of reconcile goroutines (default 4).
	Workers int
	// PollInterval is the fallback poll when no notification arrives (default 1s).
	PollInterval time.Duration
	// SweepInterval is how often expired leases are swept (default 5s).
	SweepInterval time.Duration
	// MaxLeaseCount is how many lease expiries a task survives before it
	// fails as lost (default 3).
	MaxLeaseCount int
	Log           *slog.Logger
	// Attester signs node and run attestations in the transaction that
	// finishes them (DESIGN §19.2). Nil signs nothing.
	Attester Attester
}

// Attester is called after a non-empty Decision is applied, in the same
// transaction.
type Attester interface {
	AfterApply(ctx context.Context, q *db.Queries, run db.Run, d Decision, now time.Time) error
}

// Engine runs reconcile workers and the lease sweeper on one replica.
// Any number of replicas may run against the same database (DESIGN §9.3).
type Engine struct {
	store *store.Store
	rec   *Reconciler
	opts  Options
	log   *slog.Logger
	wake  chan struct{}
	// hooks lets crash tests inject failures; nil in production.
	hooks *hooks
}

type hooks struct {
	afterApply  func(runID string) // inside the transaction, before commit
	afterCommit func(runID string)
}

// New creates an engine.
func New(st *store.Store, opts Options) (*Engine, error) {
	rec, err := NewReconciler()
	if err != nil {
		return nil, err
	}
	if opts.Workers <= 0 {
		opts.Workers = 4
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.SweepInterval <= 0 {
		opts.SweepInterval = 5 * time.Second
	}
	if opts.MaxLeaseCount <= 0 {
		opts.MaxLeaseCount = 3
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{store: st, rec: rec, opts: opts, log: log, wake: make(chan struct{}, opts.Workers)}, nil
}

// Reconciler returns the engine's pure reconciler.
func (e *Engine) Reconciler() *Reconciler { return e.rec }

// wakeupChannel is the channel Apply notifies when it adds a wakeup.
const wakeupChannel = "bloomery_wakeup"

// Listener restart backoff: notifications are an optimisation (polling
// keeps the engine correct), so a lost listener is retried, not fatal.
const (
	listenRetryMin = time.Second
	listenRetryMax = 30 * time.Second
)

// Run starts the listener, workers and sweeper and blocks until ctx ends.
// A listener that cannot start fails Run, so a misconfigured database URL
// (ErrNotificationsLost) is seen at start; one that stops later is
// restarted with backoff.
func (e *Engine) Run(ctx context.Context) error {
	listenErr, err := e.listen(ctx)
	if err != nil {
		return fmt.Errorf("engine: %w", err)
	}
	var wg sync.WaitGroup
	for range e.opts.Workers {
		wg.Go(func() { e.workLoop(ctx) })
	}
	wg.Go(func() { e.sweepLoop(ctx) })
	e.keepListening(ctx, listenErr)
	wg.Wait()
	return nil
}

func (e *Engine) listen(ctx context.Context) (<-chan error, error) {
	return e.store.Listen(ctx, wakeupChannel, func(string) { e.poke() })
}

// keepListening restarts the listener whenever it stops, until ctx ends.
func (e *Engine) keepListening(ctx context.Context, listenErr <-chan error) {
	for {
		err := <-listenErr
		if err == nil || ctx.Err() != nil {
			return
		}
		e.log.WarnContext(ctx, "wakeup listener stopped; polling until it is back", "error", err)
		if listenErr = e.relisten(ctx); listenErr == nil {
			return
		}
	}
}

// relisten starts the listener again, backing off between attempts. It
// returns nil when ctx ends first.
func (e *Engine) relisten(ctx context.Context) <-chan error {
	for wait := listenRetryMin; ; wait = min(wait*2, listenRetryMax) {
		sleep(ctx, wait)
		if ctx.Err() != nil {
			return nil
		}
		listenErr, err := e.listen(ctx)
		if err == nil {
			e.log.InfoContext(ctx, "wakeup listener restarted")
			e.poke() // it missed what was notified meanwhile
			return listenErr
		}
		e.log.WarnContext(ctx, "restart wakeup listener", "error", err)
	}
}

// poke wakes idle workers without blocking.
func (e *Engine) poke() {
	for range e.opts.Workers {
		select {
		case e.wake <- struct{}{}:
		default:
			return
		}
	}
}

func (e *Engine) workLoop(ctx context.Context) {
	for ctx.Err() == nil {
		did, err := e.Step(ctx)
		switch {
		case errors.Is(err, errBusy):
			sleep(ctx, 20*time.Millisecond)
		case err != nil && ctx.Err() == nil:
			e.log.ErrorContext(ctx, "reconcile failed", "error", err)
			sleep(ctx, e.opts.PollInterval)
		case did:
			continue
		default:
			select {
			case <-ctx.Done():
			case <-e.wake:
			case <-time.After(e.opts.PollInterval):
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// errBusy means the claimed run is locked by another writer; try later.
var errBusy = errors.New("engine: run busy")

// busyDelay postpones a run whose lock is held, so workers move on to other
// due runs instead of re-claiming it. The writer holding the lock wakes the
// run again (LEAST(due_at)), so nothing waits longer than this.
const busyDelay = 50 * time.Millisecond

// Step reconciles at most one due run. It reports whether it did.
//
// One transaction per run (ADR 0010): claim the wakeup row (SKIP LOCKED),
// try the run's advisory lock, load, reconcile, apply, then reschedule or
// delete the wakeup. A crash anywhere before commit leaves the wakeup in
// place, so the run is picked up again.
func (e *Engine) Step(ctx context.Context) (bool, error) {
	var runID string
	var done applied
	busy := false
	err := e.store.InTx(ctx, func(q *db.Queries) error {
		now, err := q.DBNow(ctx)
		if err != nil {
			return fmt.Errorf("read clock: %w", err)
		}
		claims, err := q.ClaimWakeups(ctx, db.ClaimWakeupsParams{DueAt: ts(now.Time), Limit: 1})
		if err != nil {
			return fmt.Errorf("claim wakeup: %w", err)
		}
		if len(claims) == 0 {
			return nil
		}
		id := claims[0].RunID
		locked, err := q.TryLockRun(ctx, id)
		if err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		if !locked {
			busy = true
			if err := q.SetWakeup(ctx, db.SetWakeupParams{RunID: id, DueAt: ts(now.Time.Add(busyDelay))}); err != nil {
				return fmt.Errorf("postpone busy run: %w", err)
			}
			return nil
		}
		runID = idString(id)
		if done, err = e.reconcileRun(ctx, q, id, now.Time); err != nil {
			return fmt.Errorf("run %s: %w", runID, err)
		}
		if e.hooks != nil && e.hooks.afterApply != nil {
			e.hooks.afterApply(runID)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if busy {
		return false, errBusy
	}
	if runID != "" {
		emitSpans(ctx, done)
		e.wakeFamily(ctx, done)
	}
	if runID != "" && e.hooks != nil && e.hooks.afterCommit != nil {
		e.hooks.afterCommit(runID)
	}
	return runID != "", nil
}

// wakeFamily wakes the runs a finished run affects, after its commit
// (ADR 0044): its parent, which waits on it in a subflow node, and its
// active children, which end with it. A transaction never writes another
// run, so two runs cannot deadlock; a wake lost to a crash is repaired by
// Sweep.
func (e *Engine) wakeFamily(ctx context.Context, done applied) {
	if done.d.RunTransition == nil || !done.d.RunTransition.To.Terminal() {
		return
	}
	err := e.store.InTx(ctx, func(q *db.Queries) error {
		runs, err := q.ListActiveChildRunIDs(ctx, done.row.ID)
		if err != nil {
			return fmt.Errorf("list child runs: %w", err)
		}
		if done.row.ParentRunID.Valid {
			runs = append(runs, done.row.ParentRunID)
		}
		for _, id := range runs {
			if err := Wake(ctx, q, id, done.now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		e.log.WarnContext(ctx, "waking related runs failed; the sweeper will", "run_id", idString(done.row.ID), "error", err)
	}
}

// applied is what one committed reconcile changed, for spans.
type applied struct {
	row db.Run
	st  RunState
	d   Decision
	now time.Time
}

func (e *Engine) reconcileRun(ctx context.Context, q *db.Queries, id pgtype.UUID, now time.Time) (applied, error) {
	row, snap, st, err := Load(ctx, q, id)
	if err != nil && !errors.Is(err, ErrCorruptState) {
		return applied{}, err // a database error: roll back and retry
	}
	if row.HeldAt.Valid || RunStatus(row.Status).Terminal() {
		// Held runs wait for a resume (ADR 0067); a finished run has
		// nothing left to do.
		return applied{}, q.DeleteWakeup(ctx, id)
	}
	if err != nil {
		e.log.ErrorContext(ctx, "cannot load run; holding it", "run_id", idString(id), "error", err)
		return applied{}, hold(ctx, q, row, err, now)
	}
	d, rerr := e.safeReconcile(snap, st, now)
	if rerr != nil {
		e.log.ErrorContext(ctx, "cannot reconcile run; holding it", "run_id", st.Run.ID, "error", rerr)
		return applied{}, hold(ctx, q, row, rerr, now)
	}
	if err := Apply(ctx, q, row, d, now); err != nil {
		return applied{}, err
	}
	if e.opts.Attester != nil && !d.Empty() {
		if err := e.opts.Attester.AfterApply(ctx, q, row, d, now); err != nil {
			return applied{}, fmt.Errorf("attest: %w", err)
		}
	}
	switch {
	case st.Run.Status.Terminal() || (d.RunTransition != nil && d.RunTransition.To.Terminal()):
		err = q.DeleteWakeup(ctx, id)
	case !d.Empty():
		err = q.SetWakeup(ctx, db.SetWakeupParams{RunID: id, DueAt: ts(now)}) // state changed: reconcile again
	case d.WakeAt != nil:
		err = q.SetWakeup(ctx, db.SetWakeupParams{RunID: id, DueAt: ts(*d.WakeAt)})
	default:
		err = q.DeleteWakeup(ctx, id)
	}
	if err != nil {
		return applied{}, fmt.Errorf("reschedule: %w", err)
	}
	if !d.Empty() {
		e.log.DebugContext(ctx, "reconciled", "run_id", st.Run.ID, "transitions", len(d.Transitions),
			"created", len(d.CreateNodes), "tasks", len(d.EnqueueTasks))
	}
	return applied{row: row, st: st, d: d, now: now}, nil
}

// safeReconcile turns a panic in Reconcile into an error.
func (e *Engine) safeReconcile(snap Snapshot, st RunState, now time.Time) (d Decision, err error) {
	defer func() {
		if p := recover(); p != nil {
			d, err = Decision{}, fmt.Errorf("reconcile panicked: %v", p)
		}
	}()
	return e.rec.Reconcile(snap, st, now)
}

func (e *Engine) sweepLoop(ctx context.Context) {
	t := time.NewTicker(e.opts.SweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := e.Sweep(ctx); err != nil && ctx.Err() == nil {
				e.log.ErrorContext(ctx, "lease sweep failed", "error", err)
			}
		}
	}
}

// Error code of a task whose leases kept expiring.
const ErrCodeLost = "lost"

// Event types for task leases.
const (
	EventTaskRequeued = "dev.bloomery.task.requeued"
	EventTaskLost     = "dev.bloomery.task.lost"
)

// Sweep returns expired leases to the queue, or fails tasks that exceeded
// MaxLeaseCount (DESIGN §7.2). It returns how many tasks it changed.
func (e *Engine) Sweep(ctx context.Context) (int, error) {
	now, err := e.store.Queries().DBNow(ctx)
	if err != nil {
		return 0, fmt.Errorf("read clock: %w", err)
	}
	expired, err := e.store.Queries().ListExpiredLeaseIDs(ctx, db.ListExpiredLeaseIDsParams{LeaseExpiresAt: now, Limit: 100})
	if err != nil {
		return 0, fmt.Errorf("list expired leases: %w", err)
	}
	changed := 0
	for _, x := range expired {
		did, err := e.sweepOne(ctx, x.RunID, x.ID)
		if err != nil {
			return changed, err
		}
		if did {
			changed++
		}
	}
	woken, err := e.wakeStranded(ctx, now.Time)
	return changed + woken, err
}

// wakeStranded wakes subflow runs whose post-commit wake was lost (ADR
// 0044).
func (e *Engine) wakeStranded(ctx context.Context, now time.Time) (int, error) {
	n := 0
	err := e.store.InTx(ctx, func(q *db.Queries) error {
		ids, err := q.ListStrandedSubflowRuns(ctx, db.ListStrandedSubflowRunsParams{MaxRows: 100, Now: ts(now)})
		if err != nil {
			return fmt.Errorf("list stranded subflow runs: %w", err)
		}
		for _, id := range ids {
			if err := Wake(ctx, q, id, now); err != nil {
				return err
			}
		}
		n = len(ids)
		return nil
	})
	return n, err
}

func (e *Engine) sweepOne(ctx context.Context, runID, taskID pgtype.UUID) (bool, error) {
	did := false
	err := e.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, runID); err != nil { // same lock order as every writer (ADR 0010)
			return fmt.Errorf("lock run: %w", err)
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return fmt.Errorf("read clock: %w", err)
		}
		t, err := q.GetTaskForUpdate(ctx, taskID)
		if err != nil {
			return fmt.Errorf("load task: %w", err)
		}
		if !TaskStatus(t.Status).Active() || t.Status == string(TaskQueued) || !t.LeaseExpiresAt.Valid || !t.LeaseExpiresAt.Time.Before(now.Time) {
			return nil // finished or renewed meanwhile
		}
		run, err := q.GetRun(ctx, runID)
		if err != nil {
			return fmt.Errorf("load run: %w", err)
		}
		event, action := EventTaskRequeued, "task.requeue"
		if int(t.LeaseCount)+1 > e.opts.MaxLeaseCount {
			event, action = EventTaskLost, "task.lost"
			terr, _ := json.Marshal(Error{Code: ErrCodeLost, Message: fmt.Sprintf("lease expired %d times", t.LeaseCount+1)})
			if _, err := q.FinishTask(ctx, db.FinishTaskParams{ID: taskID, Status: string(TaskFailed), Error: terr, FinishedAt: now}); err != nil {
				return fmt.Errorf("fail task: %w", err)
			}
		} else if _, err := q.RequeueTask(ctx, taskID); err != nil {
			return fmt.Errorf("requeue task: %w", err)
		}
		if err := recordTaskEvent(ctx, q, run, t, event, action, now.Time); err != nil {
			return err
		}
		did = true
		return Wake(ctx, q, runID, now.Time)
	})
	return did, err
}

func recordTaskEvent(ctx context.Context, q *db.Queries, run db.Run, t db.Task, event, action string, now time.Time) error {
	data := map[string]any{"runId": idString(run.ID), "taskId": idString(t.ID), "leaseCount": t.LeaseCount + 1}
	if err := enqueueEvent(ctx, q, Event{Type: event, Subject: "task/" + idString(t.ID), Data: data}, now); err != nil {
		return err
	}
	raw, _ := json.Marshal(data)
	_, err := audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: EngineActor, Action: action,
		Target: "task/" + idString(t.ID), Data: raw})
	return err
}

// NewID returns a random (v4) UUID.
func NewID() pgtype.UUID {
	var u pgtype.UUID
	_, _ = rand.Read(u.Bytes[:]) // crypto/rand.Read never fails
	u.Bytes[6] = (u.Bytes[6] & 0x0f) | 0x40
	u.Bytes[8] = (u.Bytes[8] & 0x3f) | 0x80
	u.Valid = true
	return u
}

// RunBranch is the run's integration branch: bloomery/run-<first 12 hex
// digits of the run id> (DESIGN §18.1, ADR 0012).
func RunBranch(runID string) string {
	short := strings.ReplaceAll(runID, "-", "")
	if len(short) > 12 {
		short = short[:12]
	}
	return "bloomery/run-" + short
}

// NewRun is what CreateRun needs.
type NewRun struct {
	OrgID, ProjectID, WorkflowRevID pgtype.UUID
	Project, Workflow               string
	Snapshot                        Snapshot
	Inputs                          map[string]any
	TriggeredBy                     string
	// Schedule names the project schedule that started the run (ADR 0036).
	Schedule string
	// ParentRunID and ParentNodeID are set on a child run started by a
	// subflow node, at Depth below the top run (ADR 0044). BudgetUSD is its
	// run ceiling; nil leaves the policy's.
	ParentRunID, ParentNodeID pgtype.UUID
	Depth                     int
	BudgetUSD                 *float64
}

// CreateRun inserts a pending run with its frozen snapshot, audits it and
// wakes the engine, in the caller's transaction.
func CreateRun(ctx context.Context, q *db.Queries, nr NewRun, now time.Time) (db.Run, error) {
	snap, err := json.Marshal(nr.Snapshot)
	if err != nil {
		return db.Run{}, fmt.Errorf("encode snapshot: %w", err)
	}
	inputs := nr.Inputs
	if inputs == nil {
		inputs = map[string]any{}
	}
	rawInputs, err := json.Marshal(inputs)
	if err != nil {
		return db.Run{}, fmt.Errorf("encode inputs: %w", err)
	}
	var budget pgtype.Numeric
	if nr.BudgetUSD != nil {
		if err := budget.Scan(fmt.Sprintf("%.6f", max(*nr.BudgetUSD, 0))); err != nil {
			return db.Run{}, fmt.Errorf("encode budget: %w", err)
		}
	}
	id := NewID()
	row, err := q.InsertRun(ctx, db.InsertRunParams{
		ID: id, OrgID: nr.OrgID, ProjectID: nr.ProjectID, Project: nr.Project, Workflow: nr.Workflow,
		WorkflowRevID: nr.WorkflowRevID, Snapshot: snap, Inputs: rawInputs, TriggeredBy: nr.TriggeredBy,
		Branch: RunBranch(idString(id)), CreatedAt: ts(now), BudgetUsd: budget,
		ParentRunID: nr.ParentRunID, ParentNodeID: nr.ParentNodeID, Depth: int32(nr.Depth), //nolint:gosec // at most api.MaxSubflowDepth
	})
	if err != nil {
		return row, fmt.Errorf("insert run: %w", err)
	}
	data := map[string]any{"project": nr.Project, "workflow": nr.Workflow, "generation": nr.Snapshot.WorkflowGeneration}
	if nr.Schedule != "" {
		data["schedule"] = nr.Schedule
	}
	if nr.Snapshot.Source != "" {
		data["source"] = nr.Snapshot.Source
	}
	if nr.ParentRunID.Valid {
		data["parentRunId"] = idString(nr.ParentRunID)
	}
	raw, _ := json.Marshal(data)
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: nr.OrgID, Time: now, Actor: nr.TriggeredBy,
		Action: "run.create", Target: "run/" + idString(id), Data: raw}); err != nil {
		return row, err
	}
	return row, Wake(ctx, q, id, now)
}
