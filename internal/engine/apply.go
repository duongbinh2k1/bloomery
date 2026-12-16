package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/telemetry"
)

// EngineActor is the audit actor for changes the engine makes on its own.
const EngineActor = "system:engine"

// Apply writes a Decision for run inside the caller's transaction: state
// changes, outbox events and one audit entry (DESIGN §9.1). It does not touch
// the run's wakeup; the worker does that in the same transaction.
func Apply(ctx context.Context, q *db.Queries, run db.Run, d Decision, now time.Time) error {
	if d.Empty() {
		return nil
	}
	for _, t := range d.Transitions {
		if err := applyTransition(ctx, q, t, now); err != nil {
			return err
		}
	}
	created, err := createNodes(ctx, q, run, d.CreateNodes, now)
	if err != nil {
		return err
	}
	for _, t := range d.EnqueueTasks {
		if err := enqueueTask(ctx, q, run.ID, t, now); err != nil {
			return err
		}
	}
	for _, id := range d.CancelTasks {
		if _, err := q.CancelTask(ctx, db.CancelTaskParams{ID: mustID(id), FinishedAt: ts(now)}); err != nil {
			return fmt.Errorf("cancel task %s: %w", id, err)
		}
	}
	for _, c := range d.ConsumeSignals {
		n, err := q.ConsumeSignal(ctx, db.ConsumeSignalParams{ID: mustID(c.SignalID), ConsumedByNode: mustID(c.NodeID)})
		if err != nil {
			return fmt.Errorf("consume signal %s: %w", c.SignalID, err)
		}
		if n == 0 {
			return fmt.Errorf("signal %s already consumed: %w", c.SignalID, ErrConflict)
		}
	}
	for _, a := range d.Artifacts {
		if err := storeArtifact(ctx, q, run.ID, a, now); err != nil {
			return err
		}
	}
	for _, c := range d.StartRuns {
		if err := startChild(ctx, q, run, c, now); err != nil {
			return err
		}
	}
	if rt := d.RunTransition; rt != nil {
		if err := applyRunTransition(ctx, q, run.ID, *rt, now); err != nil {
			return err
		}
	}
	for _, e := range d.Events {
		if err := enqueueEvent(ctx, q, e, now); err != nil {
			return err
		}
	}
	return auditDecision(ctx, q, run, d, created, now)
}

func enqueueEvent(ctx context.Context, q *db.Queries, e Event, now time.Time) error {
	return outbox.Enqueue(ctx, q, outbox.Event{Type: e.Type, Subject: e.Subject, Data: e.Data, Time: now})
}

func applyTransition(ctx context.Context, q *db.Queries, t NodeTransition, now time.Time) error {
	outputs, err := encodeJSON(t.Outputs)
	if err != nil {
		return fmt.Errorf("encode outputs: %w", err)
	}
	nerr, err := encodeJSON(t.Error)
	if err != nil {
		return fmt.Errorf("encode node error: %w", err)
	}
	p := db.UpdateNodeStateParams{ID: mustID(t.NodeID), Version: t.Version, Status: string(t.To), Outputs: outputs, Error: nerr}
	if t.Start {
		p.StartedAt = ts(now)
	}
	if t.Finish {
		p.FinishedAt = ts(now)
	}
	if t.To == NodeWaitingApproval {
		p.WaitingSince = ts(now)
	}
	if _, err := q.UpdateNodeState(ctx, p); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("node %s version %d: %w", t.NodeID, t.Version, ErrConflict)
		}
		return fmt.Errorf("update node %s: %w", t.NodeID, err)
	}
	return nil
}

func createNodes(ctx context.Context, q *db.Queries, run db.Run, spawns []NodeSpawn, now time.Time) ([]string, error) {
	created := make([]string, 0, len(spawns))
	for _, s := range spawns {
		p := db.InsertNodeParams{
			RunID: run.ID, NodeKey: s.Key, Visit: int32(s.Visit), Type: s.Type, Status: string(NodeReady),
			Feedback: s.Feedback, TriggeredBy: s.TriggeredBy, ReadyAt: ts(now),
		}
		if s.Pending {
			p.Status = string(NodePending)
		}
		if s.ItemIndex != nil {
			p.ItemIndex = pgtype.Int4{Int32: int32(*s.ItemIndex), Valid: true} //nolint:gosec // bounded by MaxForeachItems
			p.ParentNodeID = mustID(s.ParentID)
		}
		_, err := q.InsertNode(ctx, p)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return nil, fmt.Errorf("node %s/%d exists: %w", s.Key, s.Visit, ErrConflict)
			}
			return nil, fmt.Errorf("create node %s/%d: %w", s.Key, s.Visit, err)
		}
		if s.ItemIndex != nil {
			created = append(created, fmt.Sprintf("%s/%d[%d]", s.Key, s.Visit, *s.ItemIndex))
			continue
		}
		created = append(created, fmt.Sprintf("%s/%d", s.Key, s.Visit))
	}
	return created, nil
}

// JobSpecDigest is sha256 over the RFC 8785 canonical JSON (DESIGN §12.3).
// Callers must strip credentials first.
func JobSpecDigest(jobspec map[string]any) ([]byte, []byte, error) {
	raw, err := json.Marshal(jobspec)
	if err != nil {
		return nil, nil, fmt.Errorf("encode jobspec: %w", err)
	}
	canon, err := jcs.Transform(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("canonicalize jobspec: %w", err)
	}
	sum := sha256.Sum256(canon)
	return canon, sum[:], nil
}

// enqueueTask assigns the task id, puts it in the JobSpec and then computes
// the digest, so the digest covers the id (ADR 0012).
func enqueueTask(ctx context.Context, q *db.Queries, runID pgtype.UUID, t TaskSpec, now time.Time) error {
	id := NewID()
	spec := make(map[string]any, len(t.JobSpec)+1)
	for k, v := range t.JobSpec {
		spec[k] = v
	}
	spec["taskId"] = idString(id)
	// The runner parents its spans to the task span (DESIGN §22.1).
	spec["trace"] = map[string]any{"traceparent": telemetry.Traceparent(idString(runID), idString(id))}
	canon, digest, err := JobSpecDigest(spec)
	if err != nil {
		return err
	}
	_, err = q.InsertTask(ctx, db.InsertTaskParams{
		ID: id, NodeID: mustID(t.NodeID), RunID: runID, Kind: t.Kind, Jobspec: canon, JobspecDigest: digest,
		Attempt: int32(t.Attempt), IdempotencyKey: t.IdempotencyKey, CreatedAt: ts(now),
		ReqHarness: t.ReqHarness, ReqIsolation: int32(t.ReqIsolation),
		Pool: cmp.Or(t.Pool, api.DefaultRunnerPool), ReqLabels: nonNil(t.ReqLabels),
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) { // ErrNoRows: the task already exists (idempotent)
		return fmt.Errorf("enqueue task %s: %w", t.IdempotencyKey, err)
	}
	return nil
}

func storeArtifact(ctx context.Context, q *db.Queries, runID pgtype.UUID, a ArtifactSpec, now time.Time) error {
	sum := sha256.Sum256(a.Content)
	_, err := q.InsertArtifact(ctx, db.InsertArtifactParams{
		RunID: runID, NodeID: mustID(a.NodeID), Name: a.Name, Path: a.Path, Sha256: sum[:],
		Size: int64(len(a.Content)), StoreUri: "inline:", MediaType: a.MediaType, Content: a.Content, CreatedAt: ts(now),
	})
	if err != nil {
		return fmt.Errorf("store artifact %s: %w", a.Name, err)
	}
	return nil
}

// startChild creates a subflow node's child run (ADR 0044) in the parent's
// transaction. It writes only the new run's rows, so it never waits on
// another run.
func startChild(ctx context.Context, q *db.Queries, parent db.Run, c ChildRunSpec, now time.Time) error {
	rev, err := ParseID(c.WorkflowRevID)
	if err != nil {
		return fmt.Errorf("subflow %s: %w", c.Workflow, err)
	}
	_, err = CreateRun(ctx, q, NewRun{OrgID: parent.OrgID, ProjectID: parent.ProjectID, WorkflowRevID: rev,
		Project: parent.Project, Workflow: c.Workflow, Snapshot: c.Snapshot, Inputs: c.Inputs, TriggeredBy: c.TriggeredBy,
		ParentRunID: parent.ID, ParentNodeID: mustID(c.NodeID), Depth: int(parent.Depth) + 1, BudgetUSD: c.BudgetUSD}, now)
	if err != nil {
		return fmt.Errorf("start subflow %s: %w", c.Workflow, err)
	}
	return nil
}

func applyRunTransition(ctx context.Context, q *db.Queries, runID pgtype.UUID, rt RunTransition, now time.Time) error {
	rerr, err := encodeJSON(rt.Error)
	if err != nil {
		return fmt.Errorf("encode run error: %w", err)
	}
	var outputs []byte
	if rt.Outputs != nil {
		if outputs, err = json.Marshal(rt.Outputs); err != nil {
			return fmt.Errorf("encode run outputs: %w", err)
		}
	}
	p := db.UpdateRunStateParams{ID: runID, Version: rt.Version, Status: string(rt.To), Error: rerr, Outputs: outputs}
	if rt.To == RunRunning {
		p.StartedAt = ts(now)
	}
	if rt.To.Terminal() {
		p.FinishedAt = ts(now)
	}
	if _, err := q.UpdateRunState(ctx, p); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("run %s version %d: %w", idString(runID), rt.Version, ErrConflict)
		}
		return fmt.Errorf("update run %s: %w", idString(runID), err)
	}
	return nil
}

func auditDecision(ctx context.Context, q *db.Queries, run db.Run, d Decision, created []string, now time.Time) error {
	nodes := make([]map[string]any, 0, len(d.Transitions))
	for _, t := range d.Transitions {
		nodes = append(nodes, map[string]any{"node": t.NodeID, "to": string(t.To)})
	}
	data := map[string]any{"nodes": nodes, "created": created, "tasks": len(d.EnqueueTasks),
		"canceledTasks": len(d.CancelTasks), "signals": len(d.ConsumeSignals), "artifacts": len(d.Artifacts)}
	if d.RunTransition != nil {
		data["run"] = string(d.RunTransition.To)
	}
	if len(d.StartRuns) > 0 {
		data["startedRuns"] = len(d.StartRuns)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	_, err = audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: EngineActor,
		Action: "run.reconcile", Target: "run/" + idString(run.ID), Data: raw})
	return err
}

// Wake schedules an immediate reconcile of run and notifies workers. Every
// writer that changes a run calls it in the same transaction, after taking
// the run lock (ADR 0010). The wakeup is due by the database's clock, not
// the caller's: workers claim by that clock, and a caller whose clock runs
// ahead would otherwise hold the run back by the difference.
func Wake(ctx context.Context, q *db.Queries, runID pgtype.UUID) error {
	if err := q.UpsertWakeupNow(ctx, runID); err != nil {
		return fmt.Errorf("wake run %s: %w", idString(runID), err)
	}
	if err := q.NotifyWakeup(ctx, runID); err != nil {
		return fmt.Errorf("notify run %s: %w", idString(runID), err)
	}
	return nil
}
