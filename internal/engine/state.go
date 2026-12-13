package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// ErrConflict means an optimistic version check failed: someone else changed
// the run since it was loaded. The transaction must be rolled back.
var ErrConflict = errors.New("engine: concurrent modification")

// ParseID converts a textual UUID.
func ParseID(s string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		return u, fmt.Errorf("invalid id %q: %w", s, err)
	}
	return u, nil
}

func mustID(s string) pgtype.UUID {
	u, err := ParseID(s)
	if err != nil {
		panic(err) // ids in a Decision come from rows we loaded
	}
	return u
}

func idString(u pgtype.UUID) string { return audit.UUIDString(u) }

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func optTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func decodeMap(b []byte) (map[string]any, error) {
	if len(b) == 0 {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func decodeError(b []byte) (*Error, error) {
	if len(b) == 0 {
		return nil, nil
	}
	var e Error
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, err
	}
	return &e, nil
}

func encodeJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	if e, ok := v.(*Error); ok && e == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// ErrCorruptState wraps errors decoding a run's stored state: retrying
// cannot help, so the engine holds the run (ADR 0067).
var ErrCorruptState = errors.New("corrupt run state")

// corrupt is a decoding error, wrapping ErrCorruptState.
func corrupt(format string, args ...any) error {
	return fmt.Errorf("%w: %w", ErrCorruptState, fmt.Errorf(format, args...))
}

// DecodeSnapshot parses a run's frozen snapshot.
func DecodeSnapshot(b []byte) (Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return s, corrupt("decode snapshot: %w", err)
	}
	return s, nil
}

// Load reads everything Reconcile needs about one run.
func Load(ctx context.Context, q *db.Queries, runID pgtype.UUID) (db.Run, Snapshot, RunState, error) {
	row, err := q.GetRun(ctx, runID)
	if err != nil {
		return row, Snapshot{}, RunState{}, fmt.Errorf("load run %s: %w", idString(runID), err)
	}
	snap, err := DecodeSnapshot(row.Snapshot)
	if err != nil {
		return row, snap, RunState{}, err
	}
	st, err := loadState(ctx, q, row)
	return row, snap, st, err
}

func loadState(ctx context.Context, q *db.Queries, row db.Run) (RunState, error) {
	var st RunState
	inputs, err := decodeMap(row.Inputs)
	if err != nil {
		return st, corrupt("decode inputs: %w", err)
	}
	st.Run = Run{
		ID: idString(row.ID), Status: RunStatus(row.Status), Inputs: inputs, TriggeredBy: row.TriggeredBy,
		Branch: row.Branch, CancelRequested: row.CancelRequestedBy.Valid, CancelReason: row.CancelReason.String,
		Version: row.Version, CostUSD: numeric(row.CostUsd), BudgetUSD: optNumeric(row.BudgetUsd), Depth: int(row.Depth),
	}
	if err := loadFamily(ctx, q, row, &st); err != nil {
		return st, err
	}
	nodes, err := q.ListNodes(ctx, row.ID)
	if err != nil {
		return st, fmt.Errorf("list nodes: %w", err)
	}
	for _, n := range nodes {
		node, err := nodeFromRow(n)
		if err != nil {
			return st, err
		}
		st.Nodes = append(st.Nodes, node)
	}
	tasks, err := q.ListTasks(ctx, row.ID)
	if err != nil {
		return st, fmt.Errorf("list tasks: %w", err)
	}
	for _, t := range tasks {
		task, err := taskFromRow(t)
		if err != nil {
			return st, err
		}
		st.Tasks = append(st.Tasks, task)
	}
	approvals, err := q.ListApprovals(ctx, row.ID)
	if err != nil {
		return st, fmt.Errorf("list approvals: %w", err)
	}
	for _, a := range approvals {
		ap := Approval{NodeID: idString(a.NodeID), UserID: a.UserID, Decision: a.Decision, Comment: a.Comment, CreatedAt: a.CreatedAt.Time, Role: a.Role}
		if len(a.Form) > 0 {
			if err := json.Unmarshal(a.Form, &ap.Form); err != nil {
				return st, corrupt("decode approval form: %w", err)
			}
		}
		st.Approvals = append(st.Approvals, ap)
	}
	signals, err := q.ListSignals(ctx, row.ID)
	if err != nil {
		return st, fmt.Errorf("list signals: %w", err)
	}
	for _, s := range signals {
		payload, err := decodeMap(s.Payload)
		if err != nil {
			return st, corrupt("decode signal payload: %w", err)
		}
		st.Signals = append(st.Signals, Signal{ID: idString(s.ID), Name: s.Name, Payload: payload,
			Consumed: s.ConsumedByNode.Valid, CreatedAt: s.CreatedAt.Time})
	}
	artifacts, err := q.ListArtifacts(ctx, row.ID)
	if err != nil {
		return st, fmt.Errorf("list artifacts: %w", err)
	}
	for _, a := range artifacts {
		st.Artifacts = append(st.Artifacts, Artifact{NodeID: idString(a.NodeID), Name: a.Name, Path: a.Path,
			SHA256: fmt.Sprintf("%x", a.Sha256)})
	}
	return st, nil
}

// loadFamily reads the status of the run's parent and of the runs its
// subflow nodes started (ADR 0044). These are plain reads: a reconcile
// locks only its own run.
func loadFamily(ctx context.Context, q *db.Queries, row db.Run, st *RunState) error {
	if row.ParentRunID.Valid {
		status, err := q.GetRunStatus(ctx, row.ParentRunID)
		if err != nil {
			return fmt.Errorf("load parent run: %w", err)
		}
		st.Parent = &ParentRun{ID: idString(row.ParentRunID), Status: RunStatus(status)}
	}
	children, err := q.ListChildRuns(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("list child runs: %w", err)
	}
	for _, c := range children {
		outputs, err := decodeMap(c.Outputs)
		if err != nil {
			return corrupt("decode outputs of run %s: %w", idString(c.ID), err)
		}
		cerr, err := decodeError(c.Error)
		if err != nil {
			return corrupt("decode error of run %s: %w", idString(c.ID), err)
		}
		st.Children = append(st.Children, ChildRun{ID: idString(c.ID), NodeID: optID(c.ParentNodeID),
			Status: RunStatus(c.Status), Outputs: outputs, Error: cerr})
	}
	return nil
}

func nodeFromRow(n db.NodeInstance) (Node, error) {
	outputs, err := decodeMap(n.Outputs)
	if err != nil {
		return Node{}, corrupt("decode outputs of %s: %w", n.NodeKey, err)
	}
	nerr, err := decodeError(n.Error)
	if err != nil {
		return Node{}, corrupt("decode error of %s: %w", n.NodeKey, err)
	}
	return Node{
		ID: idString(n.ID), Key: n.NodeKey, Visit: int(n.Visit), Type: n.Type, Status: NodeStatus(n.Status),
		Outputs: outputs, Error: nerr, Feedback: n.Feedback, TriggeredBy: n.TriggeredBy,
		ReadyAt: n.ReadyAt.Time, StartedAt: optTime(n.StartedAt), FinishedAt: optTime(n.FinishedAt), WaitingSince: optTime(n.WaitingSince), Version: n.Version,
		CostUSD: numeric(n.CostUsd), BudgetUSD: optNumeric(n.BudgetUsd),
		ItemIndex: optInt(n.ItemIndex), ParentID: optID(n.ParentNodeID),
	}, nil
}

func taskFromRow(t db.Task) (Task, error) {
	terr, err := decodeError(t.Error)
	if err != nil {
		return Task{}, corrupt("decode task error: %w", err)
	}
	var res struct {
		Outputs         map[string]any    `json:"outputs"`
		Commit          string            `json:"commit"`
		Branch          string            `json:"branch"`
		ProtectedReview *ProtectedReview  `json:"protectedReview"`
		Changes         *evidence.Changes `json:"changes"`
	}
	if len(t.Result) > 0 {
		if err := json.Unmarshal(t.Result, &res); err != nil {
			return Task{}, corrupt("decode task result: %w", err)
		}
	}
	return Task{ID: idString(t.ID), NodeID: idString(t.NodeID), Kind: t.Kind, Status: TaskStatus(t.Status),
		Attempt: int(t.Attempt), Outputs: res.Outputs, Error: terr, ProtectedReview: res.ProtectedReview, Changes: res.Changes,
		Commit: res.Commit, Branch: res.Branch, FinishedAt: t.FinishedAt.Time, Pool: t.Pool, ReqLabels: t.ReqLabels}, nil
}

// isNoRows reports a missing row.
func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// numeric reads a NUMERIC column; NULL or unreadable is 0.
func numeric(n pgtype.Numeric) float64 {
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

func optInt(n pgtype.Int4) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int32)
	return &v
}

func optID(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return idString(u)
}

func optNumeric(n pgtype.Numeric) *float64 {
	if !n.Valid {
		return nil
	}
	f := numeric(n)
	return &f
}
