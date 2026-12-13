//go:build integration

package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/devenv/pgtest"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

type env struct {
	st      *store.Store
	conn    *pgx.Conn
	org     pgtype.UUID
	project pgtype.UUID
	rev     pgtype.UUID
}

func newEnv(t *testing.T) *env {
	t.Helper()
	url := pgtest.Start(t)
	ctx := t.Context()
	_, err := store.MigrateUp(ctx, url)
	require.NoError(t, err)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	st, err := store.Open(ctx, url+sep+"pool_max_conns=4")
	require.NoError(t, err)
	t.Cleanup(st.Close)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	e := &env{st: st, conn: conn, org: NewID()}
	require.NoError(t, conn.QueryRow(ctx, `INSERT INTO resources (kind, scope, name, spec) VALUES ('Project', 'unit/u', 'p', '{}') RETURNING id`).Scan(&e.project))
	require.NoError(t, conn.QueryRow(ctx, `INSERT INTO resource_revisions (resource_id, generation, spec, created_by) VALUES ($1, 1, '{}', 't') RETURNING id`, e.project).Scan(&e.rev))
	return e
}

// approvalWorkflow uses only gate, human and wait nodes:
// g (n>0 ? h : w) → h (reject → g, ≤2) → w (signal go).
func approvalWorkflow() Snapshot {
	return Snapshot{Project: "p", Workflow: "wf", WorkflowGeneration: 1, Policy: PolicyValues{Values: map[string]any{}},
		Spec: api.WorkflowSpec{Start: "g", Nodes: map[string]api.Node{
			"g": {Type: api.NodeGate, When: "inputs.n > 0", Then: "h", Else: "w", MaxVisits: 5},
			"h": {Type: api.NodeHuman, OnReject: &api.OnReject{Goto: "g", MaxRejects: 2}, Next: "w"},
			"w": {Type: api.NodeWait, Signal: "go", Timeout: "1h"},
		}}}
}

func (e *env) createRun(t *testing.T, snap Snapshot) pgtype.UUID {
	t.Helper()
	var row db.Run
	err := e.st.InTx(t.Context(), func(q *db.Queries) error {
		var err error
		row, err = CreateRun(t.Context(), q, NewRun{OrgID: e.org, ProjectID: e.project, WorkflowRevID: e.rev,
			Project: "p", Workflow: "wf", Snapshot: snap, Inputs: map[string]any{"n": 1}, TriggeredBy: "alice"}, time.Now())
		return err
	})
	require.NoError(t, err)
	return row.ID
}

// decide records a human decision the way the API will: run lock, row, wakeup.
func (e *env) decide(ctx context.Context, run, node pgtype.UUID, user, decision, comment string) error {
	return e.st.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, run); err != nil {
			return err
		}
		if _, err := q.InsertApproval(ctx, db.InsertApprovalParams{NodeID: node, RunID: run, UserID: user,
			Decision: decision, Comment: comment, CreatedAt: ts(time.Now())}); err != nil && !isNoRows(err) {
			return err
		}
		return Wake(ctx, q, run, time.Now())
	})
}

func (e *env) signal(ctx context.Context, run pgtype.UUID, name string) error {
	return e.st.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, run); err != nil {
			return err
		}
		if _, err := q.InsertSignal(ctx, db.InsertSignalParams{RunID: run, Name: name, Payload: []byte(`{}`),
			SentBy: "ci", CreatedAt: ts(time.Now())}); err != nil {
			return err
		}
		return Wake(ctx, q, run, time.Now())
	})
}

// drain steps the engine until no wakeup is due.
func drain(t *testing.T, eng *Engine) {
	t.Helper()
	for range 1000 {
		did, err := eng.Step(t.Context())
		require.NoError(t, err)
		if !did {
			return
		}
	}
	t.Fatal("engine did not settle")
}

// driver plays the humans and CI for one run until it finishes. rejectFirst
// rejects the first review once.
func (e *env) drive(t *testing.T, eng *Engine, run pgtype.UUID, rejectFirst bool) db.Run {
	t.Helper()
	ctx := t.Context()
	signaled := false
	for range 100 {
		drain(t, eng)
		_, _, st, err := Load(ctx, e.st.Queries(), run)
		require.NoError(t, err)
		if st.Run.Status.Terminal() {
			row, err := e.st.Queries().GetRun(ctx, run)
			require.NoError(t, err)
			return row
		}
		for _, n := range st.Nodes {
			switch n.Status {
			case NodeWaitingApproval:
				dec := DecisionApprove
				if rejectFirst && n.Visit == 1 {
					dec = DecisionReject
				}
				require.NoError(t, e.decide(ctx, mustID(st.Run.ID), mustID(n.ID), "bob", dec, "please fix"))
			case NodeWaitingSignal:
				if !signaled {
					require.NoError(t, e.signal(ctx, mustID(st.Run.ID), "go"))
					signaled = true
				}
			}
		}
	}
	t.Fatal("run did not finish")
	return db.Run{}
}

// outcome summarises a finished run for comparison.
func (e *env) outcome(t *testing.T, run pgtype.UUID) string {
	t.Helper()
	ctx := t.Context()
	row, err := e.st.Queries().GetRun(ctx, run)
	require.NoError(t, err)
	nodes, err := e.st.Queries().ListNodes(ctx, run)
	require.NoError(t, err)
	out := row.Status + ":"
	for _, n := range nodes {
		out += fmt.Sprintf(" %s/%d=%s", n.NodeKey, n.Visit, n.Status)
	}
	var started, completed, artifacts, wakeups int
	require.NoError(t, e.conn.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE event_type = $2), count(*) FILTER (WHERE event_type = $3)
		FROM outbox WHERE subject = 'run/' || $1::uuid::text`, run, EventRunStarted, EventRunCompleted).Scan(&started, &completed))
	require.NoError(t, e.conn.QueryRow(ctx, `SELECT count(*) FROM artifacts WHERE run_id = $1`, run).Scan(&artifacts))
	require.NoError(t, e.conn.QueryRow(ctx, `SELECT count(*) FROM run_wakeups WHERE run_id = $1`, run).Scan(&wakeups))
	return out + fmt.Sprintf(" started=%d completed=%d artifacts=%d wakeups=%d", started, completed, artifacts, wakeups)
}

func TestEngineRunsApprovalWorkflow(t *testing.T) {
	e := newEnv(t)
	eng, err := New(e.st, Options{})
	require.NoError(t, err)
	run := e.createRun(t, approvalWorkflow())
	row := e.drive(t, eng, run, true)
	require.Equal(t, string(RunSucceeded), row.Status)
	require.True(t, row.StartedAt.Valid && row.FinishedAt.Valid)
	require.Equal(t, "succeeded: g/1=succeeded h/1=rejected g/2=succeeded h/2=succeeded w/1=succeeded started=1 completed=1 artifacts=1 wakeups=0",
		e.outcome(t, run))

	// The second gate visit sees the reviewer's feedback; the retro is stored.
	nodes, err := e.st.Queries().ListNodes(t.Context(), run)
	require.NoError(t, err)
	require.Equal(t, "please fix", nodes[2].Feedback)
	arts, err := e.st.Queries().ListArtifacts(t.Context(), run)
	require.NoError(t, err)
	content, err := e.st.Queries().GetArtifactContent(t.Context(), arts[0].ID)
	require.NoError(t, err)
	require.Contains(t, string(content), "**bob**: please fix")

	res, err := audit.Verify(t.Context(), e.st.Queries(), e.org)
	require.NoError(t, err, "audit chain")
	require.Positive(t, res.Entries)
}

func TestEngineWaitTimeoutFiresFromTimer(t *testing.T) {
	e := newEnv(t)
	eng, err := New(e.st, Options{})
	require.NoError(t, err)
	snap := approvalWorkflow()
	snap.Spec.Start = "w"
	snap.Spec.Nodes["w"] = api.Node{Type: api.NodeWait, Signal: "go", Timeout: "1s"}
	run := e.createRun(t, snap)
	drain(t, eng)
	var due time.Time
	require.NoError(t, e.conn.QueryRow(t.Context(), `SELECT due_at FROM run_wakeups WHERE run_id = $1`, run).Scan(&due))
	require.WithinDuration(t, time.Now().Add(time.Second), due, 2*time.Second, "the timeout is a future wakeup")
	require.Eventually(t, func() bool {
		drain(t, eng)
		row, err := e.st.Queries().GetRun(t.Context(), run)
		require.NoError(t, err)
		return row.Status == string(RunFailed)
	}, 10*time.Second, 100*time.Millisecond)
	require.Contains(t, e.outcome(t, run), "w/1=failed")
}

// TestEngineCrashAtEveryStep injects a panic at the k-th apply, before and
// after commit, for every k, and checks the run ends exactly as a clean run:
// nothing lost, nothing duplicated (DESIGN §9.3).
func TestEngineCrashAtEveryStep(t *testing.T) {
	e := newEnv(t)
	clean, err := New(e.st, Options{})
	require.NoError(t, err)
	ref := e.createRun(t, approvalWorkflow())
	e.drive(t, clean, ref, true)
	want := e.outcome(t, ref)

	for _, where := range []string{"beforeCommit", "afterCommit"} {
		for k := 1; ; k++ {
			eng, err := New(e.st, Options{})
			require.NoError(t, err)
			run := e.createRun(t, approvalWorkflow())
			runID := idString(run)
			applies, crashed := 0, false
			crash := func(id string) {
				if id != runID {
					return
				}
				applies++
				if applies == k && !crashed {
					crashed = true
					panic("injected crash")
				}
			}
			eng.hooks = &hooks{}
			if where == "beforeCommit" {
				eng.hooks.afterApply = crash
			} else {
				eng.hooks.afterCommit = crash
			}
			// A crash surfaces as a panic out of Step; the "restarted" engine continues.
			stepping := &crashTolerant{t: t, eng: eng}
			e.driveWith(t, stepping.drain, run)
			require.Equal(t, want, e.outcome(t, run), "%s crash at apply %d", where, k)
			if !crashed {
				break // k is past the last apply
			}
		}
	}
}

type crashTolerant struct {
	t   *testing.T
	eng *Engine
}

func (c *crashTolerant) drain() {
	for range 1000 {
		did, panicked := c.step()
		if !did && !panicked {
			return
		}
	}
	c.t.Fatal("engine did not settle")
}

func (c *crashTolerant) step() (did, panicked bool) {
	defer func() {
		if p := recover(); p != nil {
			panicked = true
		}
	}()
	did, err := c.eng.Step(c.t.Context())
	require.NoError(c.t, err)
	return did, false
}

func (e *env) driveWith(t *testing.T, drainFn func(), run pgtype.UUID) {
	t.Helper()
	ctx := t.Context()
	signaled := false
	for range 100 {
		drainFn()
		_, _, st, err := Load(ctx, e.st.Queries(), run)
		require.NoError(t, err)
		if st.Run.Status.Terminal() {
			return
		}
		for _, n := range st.Nodes {
			switch {
			case n.Status == NodeWaitingApproval && n.Visit == 1:
				require.NoError(t, e.decide(ctx, run, mustID(n.ID), "bob", DecisionReject, "please fix"))
			case n.Status == NodeWaitingApproval:
				require.NoError(t, e.decide(ctx, run, mustID(n.ID), "bob", DecisionApprove, ""))
			case n.Status == NodeWaitingSignal && !signaled:
				require.NoError(t, e.signal(ctx, run, "go"))
				signaled = true
			}
		}
	}
	t.Fatal("run did not finish")
}

// TestEngineConcurrentReplicas runs 4 engines (replicas) over 200 runs while
// humans and CI act concurrently. Every run must finish exactly once.
func TestEngineConcurrentReplicas(t *testing.T) {
	const replicas, runs = 4, 200
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var wg sync.WaitGroup
	for range replicas {
		eng, err := New(e.st, Options{Workers: 1, PollInterval: 50 * time.Millisecond})
		require.NoError(t, err)
		wg.Go(func() { _ = eng.Run(ctx) })
	}
	ids := make([]pgtype.UUID, runs)
	for i := range runs {
		ids[i] = e.createRun(t, approvalWorkflow())
	}
	reject := func(i int) bool { return i%3 == 0 }

	// Humans and CI: act on whatever is waiting until every run is finished.
	signaled := map[int]bool{}
	require.Eventually(t, func() bool {
		finished := 0
		for i, run := range ids {
			_, _, st, err := Load(ctx, e.st.Queries(), run)
			require.NoError(t, err)
			if st.Run.Status.Terminal() {
				finished++
				continue
			}
			for _, n := range st.Nodes {
				switch {
				case n.Status == NodeWaitingApproval:
					dec := DecisionApprove
					if reject(i) && n.Visit == 1 {
						dec = DecisionReject
					}
					require.NoError(t, e.decide(ctx, run, mustID(n.ID), "bob", dec, "fix"))
				case n.Status == NodeWaitingSignal && !signaled[i]:
					require.NoError(t, e.signal(ctx, run, "go"))
					signaled[i] = true
				}
			}
		}
		return finished == runs
	}, 2*time.Minute, 20*time.Millisecond)
	cancel()
	wg.Wait()

	for i, run := range ids {
		want := "succeeded: g/1=succeeded h/1=succeeded w/1=succeeded started=1 completed=1 artifacts=0 wakeups=0"
		if reject(i) {
			want = "succeeded: g/1=succeeded h/1=rejected g/2=succeeded h/2=succeeded w/1=succeeded started=1 completed=1 artifacts=1 wakeups=0"
		}
		require.Equal(t, want, e.outcome(t, run), "run %d", i)
	}
	res, err := audit.Verify(t.Context(), e.st.Queries(), e.org)
	require.NoError(t, err, "audit chain")
	require.Positive(t, res.Entries)
}

func TestEngineSweeperRequeuesThenLosesTask(t *testing.T) {
	e := newEnv(t)
	eng, err := New(e.st, Options{MaxLeaseCount: 2})
	require.NoError(t, err)
	snap := Snapshot{Project: "p", Workflow: "wf", Policy: PolicyValues{Values: map[string]any{}},
		Spec:          api.WorkflowSpec{Start: "a", Nodes: map[string]api.Node{"a": {Type: api.NodeAgent, Agent: "mock", Prompt: "x"}}},
		AgentProfiles: map[string]api.AgentProfileSpec{"mock": {Harness: "mock"}}}
	run := e.createRun(t, snap)
	drain(t, eng)
	tasks, err := e.st.Queries().ListTasks(t.Context(), run)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Len(t, tasks[0].JobspecDigest, 32)

	expire := func() {
		_, err := e.conn.Exec(t.Context(), `UPDATE tasks SET status = 'leased', runner_id = gen_random_uuid(),
			lease_expires_at = now() - interval '1 second' WHERE id = $1`, tasks[0].ID)
		require.NoError(t, err)
	}
	for i := 1; i <= 2; i++ {
		expire()
		n, err := eng.Sweep(t.Context())
		require.NoError(t, err)
		require.Equal(t, 1, n)
		task, err := e.st.Queries().GetTask(t.Context(), tasks[0].ID)
		require.NoError(t, err)
		require.Equal(t, string(TaskQueued), task.Status)
		require.EqualValues(t, i, task.LeaseCount)
		drain(t, eng)
	}
	expire()
	_, err = eng.Sweep(t.Context())
	require.NoError(t, err)
	drain(t, eng)
	require.Equal(t, "failed: a/1=failed started=1 completed=1 artifacts=0 wakeups=0", e.outcome(t, run))
	row, err := e.st.Queries().GetRun(t.Context(), run)
	require.NoError(t, err)
	require.Contains(t, string(row.Error), "lease expired 3 times")

	n, err := eng.Sweep(t.Context())
	require.NoError(t, err)
	require.Zero(t, n, "nothing left to sweep")
}

// A run Reconcile cannot process is held, not failed: it keeps its state
// and loses its wakeup, so it neither loops nor loses its work (ADR 0067).
func TestEngineHoldsPoisonRun(t *testing.T) {
	e := newEnv(t)
	eng, err := New(e.st, Options{})
	require.NoError(t, err)
	snap := approvalWorkflow()
	snap.Spec.Start = "missing"
	run := e.createRun(t, snap)
	did, err := eng.Step(t.Context())
	require.NoError(t, err)
	require.True(t, did)
	row := e.requireHeld(t, run, "not in the workflow snapshot") // in the same step: no wakeup left to claim
	require.Equal(t, string(RunPending), row.Status, "held where it stood, not failed")
	require.Equal(t, 1, e.auditCount(t, "run.held"))

	// Waking a held run does not reconcile it, nor hold it again.
	require.NoError(t, e.signal(t.Context(), run, "go"))
	drain(t, eng)
	e.requireHeld(t, run, "not in the workflow snapshot")
	require.Equal(t, 1, e.auditCount(t, "run.held"))
}

// A run whose state cannot be decoded is held instead of claimed again
// every second, which starved the healthy runs behind it (ADR 0067).
func TestEngineHoldsUnloadableRun(t *testing.T) {
	e := newEnv(t)
	bad := e.createRun(t, approvalWorkflow())
	_, err := e.conn.Exec(t.Context(), `UPDATE runs SET snapshot = '{"spec": 1}' WHERE id = $1`, bad)
	require.NoError(t, err)
	good := e.createRun(t, approvalWorkflow())
	eng, err := New(e.st, Options{Workers: 1})
	require.NoError(t, err)
	drain(t, eng)
	e.requireHeld(t, bad, ErrCorruptState.Error())
	row, err := e.st.Queries().GetRun(t.Context(), good)
	require.NoError(t, err)
	require.Equal(t, string(RunRunning), row.Status, "the healthy run behind it runs")
}

// requireHeld checks the run is held for a reason containing want, with no
// wakeup left.
func (e *env) requireHeld(t *testing.T, run pgtype.UUID, want string) db.Run {
	t.Helper()
	row, err := e.st.Queries().GetRun(t.Context(), run)
	require.NoError(t, err)
	require.True(t, row.HeldAt.Valid, "the run is held")
	require.Contains(t, row.HeldReason.String, want)
	var wakeups int
	require.NoError(t, e.conn.QueryRow(t.Context(), `SELECT count(*) FROM run_wakeups WHERE run_id = $1`, run).Scan(&wakeups))
	require.Zero(t, wakeups, "a held run has no wakeup")
	return row
}

func (e *env) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	require.NoError(t, e.conn.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n))
	return n
}

// TestEngineSkipsBusyRun: a run locked by another writer is postponed, so
// the worker reconciles other due runs meanwhile, then the busy one.
func TestEngineSkipsBusyRun(t *testing.T) {
	e := newEnv(t)
	eng, err := New(e.st, Options{})
	require.NoError(t, err)
	a := e.createRun(t, approvalWorkflow())
	b := e.createRun(t, approvalWorkflow())
	ctx := t.Context()

	tx, err := e.conn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('bloomery.run.' || $1::uuid::text, 0))`, a)
	require.NoError(t, err)

	_, err = eng.Step(ctx)
	require.ErrorIs(t, err, errBusy, "a is due first and locked")
	did, err := eng.Step(ctx)
	require.NoError(t, err)
	require.True(t, did, "b is reconciled while a is busy")
	rb, err := e.st.Queries().GetRun(ctx, b)
	require.NoError(t, err)
	require.Equal(t, string(RunRunning), rb.Status)

	require.NoError(t, tx.Rollback(ctx))
	require.Eventually(t, func() bool {
		_, _ = eng.Step(ctx)
		ra, err := e.st.Queries().GetRun(ctx, a)
		require.NoError(t, err)
		return ra.Status == string(RunRunning)
	}, 5*time.Second, 20*time.Millisecond)
}

// A wakeup listener whose connection dies is restarted, so runs keep
// moving on notifications rather than on the poll interval (DESIGN §9.2).
func TestEngineRestartsLostListener(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	eng, err := New(e.st, Options{Workers: 1, PollInterval: time.Hour})
	require.NoError(t, err)
	wg.Go(func() { _ = eng.Run(ctx) })

	listener := func() int {
		var pid int
		err := e.conn.QueryRow(ctx, `SELECT pid FROM pg_stat_activity WHERE query LIKE 'LISTEN %' AND pid <> pg_backend_pid()`).Scan(&pid)
		if err != nil {
			return 0
		}
		return pid
	}
	waiting := func(run pgtype.UUID) func() bool {
		return func() bool {
			_, _, st, err := Load(ctx, e.st.Queries(), run)
			require.NoError(t, err)
			for _, n := range st.Nodes {
				if n.Status == NodeWaitingApproval {
					return true
				}
			}
			return false
		}
	}
	require.Eventually(t, func() bool { return listener() != 0 }, 10*time.Second, 20*time.Millisecond)
	first := listener()
	require.Eventually(t, waiting(e.createRun(t, approvalWorkflow())), 5*time.Second, 20*time.Millisecond,
		"a notification wakes the engine; the poll interval is an hour")

	_, err = e.conn.Exec(ctx, `SELECT pg_terminate_backend($1)`, first)
	require.NoError(t, err)
	require.Eventually(t, func() bool { p := listener(); return p != 0 && p != first }, 15*time.Second, 50*time.Millisecond,
		"the listener connects again")
	require.Eventually(t, waiting(e.createRun(t, approvalWorkflow())), 5*time.Second, 20*time.Millisecond,
		"and notifications wake the engine again")
}
