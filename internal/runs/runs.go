// Package runs implements the run and inbox services (DESIGN §7, §11.3, §24):
// starting runs from a frozen snapshot, cancelling, signals and approvals.
// Every write takes the run lock, records audit and outbox, and wakes the
// engine in one transaction (ADR 0010).
package runs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Event types emitted by the run service.
const (
	EventApprovalRecorded = "dev.bloomery.approval.recorded"
	EventSignalReceived   = "dev.bloomery.signal.received"
	EventRunCancelRequest = "dev.bloomery.run.cancel_requested"
	EventMRMerged         = "dev.bloomery.mr.merged"
)

// Limits on caller input.
const (
	MaxCommentLength = 4096
	MaxPayloadBytes  = 64 << 10
	MaxPageSize      = 200
)

// SCMResolver returns the SCM provider for a repository provider name
// (Project.spec.repo.provider).
type SCMResolver func(provider string) (scm.Provider, error)

// Service is the run and inbox service.
type Service struct {
	store     *store.Store
	resources *resource.Service
	authz     authz.Authorizer
	now       func() time.Time
	scm       SCMResolver
	artifacts artifact.Store
	// Issue triggers (ADR 0029); nil identities ignores issue events.
	identities Identities
	publicURL  string
	log        *slog.Logger
	// Chat providers for approval requests (ADR 0037).
	chat ChatResolver
	// Issue trackers whose tickets start runs and follow them (ADR 0039).
	trackers TrackerResolver
	// secrets resolves secret names resources hold (ADR 0038, 0057).
	secrets plugin.Host
}

// Option configures the service.
type Option func(*Service)

// WithSCM sets how StartRun reads the default branch head (baseCommit).
// Without it, workflows that touch the repository cannot start.
func WithSCM(r SCMResolver) Option { return func(s *Service) { s.scm = r } }

// New creates the service. now defaults to time.Now; it only stamps rows,
// the engine uses the database clock.
func New(st *store.Store, resources *resource.Service, az authz.Authorizer, now func() time.Time, opts ...Option) *Service {
	if now == nil {
		now = time.Now
	}
	s := &Service{store: st, resources: resources, authz: az, now: now}
	for _, o := range opts {
		o(s)
	}
	return s
}

// View is a run with its nodes, as returned to callers.
type View struct {
	Row   db.Run
	Snap  engine.Snapshot
	State engine.RunState
}

func notFound(what string) error { return fmt.Errorf("%s: %w", what, resource.ErrNotFound) }

func reject(ref string, reason resource.Reason, field, format string, args ...any) error {
	return resource.Reject(ref, reason, field, format, args...)
}

func (s *Service) authorize(ctx context.Context, actor string, action authz.Action, project, owner string) error {
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, action, authz.Target{Kind: "Run", Scope: "project/" + project, Owner: owner})
	if err != nil {
		return fmt.Errorf("authorize %s: %w", action, err)
	}
	if !d.Allowed {
		return reject("project/"+project, resource.ReasonForbidden, "", "%s may not %s: %s", actor, action, d.Reason)
	}
	return nil
}

// StartRun freezes the workflow and policy and creates a pending run.
// idemKey, if set, makes retries return the same run.
func (s *Service) StartRun(ctx context.Context, actor, idemKey, project, workflow string, inputs map[string]any) (View, error) {
	runID, err := s.startRun(ctx, actor, idemKey, project, workflow, inputs, startHooks{})
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, runID)
}

// startHooks extend run creation for scheduled runs (ADR 0036).
type startHooks struct {
	// source is how the run is started (api.RunSources); empty means manual.
	source string
	// schedule names the schedule in the run's audit entry.
	schedule string
	// created runs in the creating transaction; an error rolls it back.
	created func(ctx context.Context, q *db.Queries, runID pgtype.UUID) error
}

func (s *Service) startRun(ctx context.Context, actor, idemKey, project, workflow string, inputs map[string]any, hooks startHooks) (pgtype.UUID, error) {
	if project == "" || workflow == "" {
		return pgtype.UUID{}, reject("run", resource.ReasonInvalid, "project", "project and workflow are required")
	}
	if err := s.authorize(ctx, actor, authz.ActionRunStart, project, ""); err != nil {
		return pgtype.UUID{}, err
	}
	req, _ := json.Marshal([]any{project, workflow, inputs})
	var runID pgtype.UUID
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		return idempotent(ctx, q, actor, "StartRun", idemKey, req, s.now(), &runID, func() (any, error) {
			source := cmp.Or(hooks.source, api.RunSourceManual)
			f, err := s.freeze(ctx, q, project, workflow, source, nil)
			if err != nil {
				return nil, err
			}
			if err := checkInputs(f.in.Workflow, inputs); err != nil {
				return nil, err
			}
			snap := f.snap
			if api.UntrustedRunSource(source) {
				snap.UntrustedInputs = slices.Sorted(maps.Keys(inputs))
			}
			if f.needsRepo {
				if snap.BaseCommit, err = s.baseCommit(ctx, project, snap.Repo); err != nil {
					return nil, err
				}
			}
			in := f.in
			row, err := engine.CreateRun(ctx, q, engine.NewRun{OrgID: in.OrgID, ProjectID: in.ProjectID, WorkflowRevID: in.WorkflowRevID,
				Project: project, Workflow: workflow, Snapshot: snap, Inputs: inputs, TriggeredBy: actor, Schedule: hooks.schedule}, s.now())
			if err != nil {
				return nil, err
			}
			if hooks.created != nil {
				if err := hooks.created(ctx, q, row.ID); err != nil {
					return nil, err
				}
			}
			return row.ID, nil
		})
	})
	return runID, err
}

func defaultBranch(p api.ProjectSpec) string {
	if p.DefaultBranch == "" {
		return "main"
	}
	return p.DefaultBranch
}

// baseCommit reads the head of the default branch (DESIGN §18.1). It runs
// inside the StartRun transaction; a local or API lookup is short.
func (s *Service) baseCommit(ctx context.Context, project string, repo engine.RepoSnapshot) (string, error) {
	ref := "project/" + project
	if s.scm == nil {
		return "", reject(ref, resource.ReasonReferenceNotFound, "spec.repo", "no SCM provider is configured on this server")
	}
	p, err := s.scm(repo.Provider)
	if err != nil {
		return "", reject(ref, resource.ReasonReferenceNotFound, "spec.repo.provider", "%v", err)
	}
	head, err := p.GetBranchHead(ctx, scm.RepoRef{Provider: repo.Provider, URL: repo.URL}, repo.DefaultBranch)
	if err != nil {
		return "", reject(ref, resource.ReasonReferenceNotFound, "spec.repo", "cannot read branch %s of %s: %v", repo.DefaultBranch, repo.URL, err)
	}
	return head, nil
}

// checkInputs validates run inputs against the workflow's declared inputs:
// required ones must be present, unknown ones are rejected and every value
// has the declared type.
func checkInputs(wf api.WorkflowSpec, inputs map[string]any) error {
	var problems []resource.Problem
	for name, in := range wf.Inputs {
		if _, ok := inputs[name]; !ok && in.Required {
			problems = append(problems, resource.Problem{Path: "inputs." + name, Message: "required input is missing"})
		}
	}
	for name, v := range inputs {
		in, ok := wf.Inputs[name]
		if !ok {
			problems = append(problems, resource.Problem{Path: "inputs." + name, Message: "the workflow does not declare this input"})
			continue
		}
		if err := in.Check(v); err != nil {
			problems = append(problems, resource.Problem{Path: "inputs." + name, Message: err.Error()})
		}
	}
	if len(problems) == 0 {
		return nil
	}
	slices.SortFunc(problems, func(a, b resource.Problem) int { return strings.Compare(a.Path, b.Path) })
	return &resource.AdmissionError{Ref: "run", Reason: resource.ReasonInvalid, Problems: problems}
}

// idempotent runs fn once per (actor, method, key). The result (a UUID) is
// stored with a hash of the request; a retry with the same key gets the
// stored result, and a different request with the same key is rejected.
func idempotent(ctx context.Context, q *db.Queries, actor, method, key string, req []byte, now time.Time,
	out *pgtype.UUID, fn func() (any, error)) error {
	if key == "" {
		res, err := fn()
		if err != nil {
			return err
		}
		*out = res.(pgtype.UUID)
		return nil
	}
	if len(key) > 255 {
		return reject(method, resource.ReasonInvalid, "Idempotency-Key", "must be at most 255 characters")
	}
	// Length-prefixed so (actor, method, key) cannot collide by concatenation.
	lockKey := fmt.Sprintf("%d:%s|%d:%s|%s", len(actor), actor, len(method), method, key)
	if err := q.LockIdempotencyKey(ctx, lockKey); err != nil {
		return fmt.Errorf("lock idempotency key: %w", err)
	}
	sum := sha256.Sum256(req)
	prev, err := q.GetIdempotency(ctx, db.GetIdempotencyParams{Actor: actor, Method: method, Key: key})
	switch {
	case err == nil:
		if string(prev.RequestHash) != string(sum[:]) {
			return reject(method, resource.ReasonConflict, "Idempotency-Key", "key already used for a different request")
		}
		var id string
		if err := json.Unmarshal(prev.Response, &id); err != nil {
			return fmt.Errorf("decode idempotent response: %w", err)
		}
		u, err := engine.ParseID(id)
		*out = u
		return err
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("load idempotency key: %w", err)
	}
	res, err := fn()
	if err != nil {
		return err
	}
	*out = res.(pgtype.UUID)
	resp, _ := json.Marshal(audit.UUIDString(*out))
	return q.InsertIdempotency(ctx, db.InsertIdempotencyParams{Actor: actor, Method: method, Key: key,
		RequestHash: sum[:], Response: resp, CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}})
}

// GetRun returns a run the caller may see.
func (s *Service) GetRun(ctx context.Context, actor, id string) (View, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return View{}, reject("run", resource.ReasonInvalid, "id", "%v", err)
	}
	v, err := s.view(ctx, runID)
	if err != nil {
		return View{}, err
	}
	if err := s.authorize(ctx, actor, authz.ActionRunRead, v.Row.Project, v.Row.TriggeredBy); err != nil {
		return View{}, err
	}
	return v, nil
}

func (s *Service) view(ctx context.Context, id pgtype.UUID) (View, error) {
	row, snap, st, err := engine.Load(ctx, s.store.Queries(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return View{}, notFound("run " + audit.UUIDString(id))
	}
	if errors.Is(err, engine.ErrCorruptState) {
		// Still show the run, and why it is held, without its nodes
		// (ADR 0067).
		return View{Row: row}, nil
	}
	if err != nil {
		return View{}, err
	}
	return View{Row: row, Snap: snap, State: st}, nil
}

// Cursor is a ListRuns position.
type Cursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"id"`
}

// ListRuns returns runs (without nodes) the caller may see, newest first.
func (s *Service) ListRuns(ctx context.Context, actor, project, status string, size int, after *Cursor) ([]db.Run, *Cursor, error) {
	if size <= 0 || size > MaxPageSize {
		size = MaxPageSize
	}
	if project != "" {
		if err := s.authorize(ctx, actor, authz.ActionRunRead, project, ""); err != nil {
			return nil, nil, err
		}
	}
	p := db.ListRunsParams{Project: project, Status: status, PageSize: int32(size + 1)}
	if after != nil {
		id, err := engine.ParseID(after.ID)
		if err != nil {
			return nil, nil, reject("runs", resource.ReasonInvalid, "page_token", "invalid page token")
		}
		p.HasCursor, p.BeforeCreated, p.BeforeID = true, pgtype.Timestamptz{Time: after.CreatedAt, Valid: true}, id
	}
	rows, err := s.store.Queries().ListRuns(ctx, p)
	if err != nil {
		return nil, nil, fmt.Errorf("list runs: %w", err)
	}
	var next *Cursor
	if len(rows) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		next = &Cursor{CreatedAt: last.CreatedAt.Time, ID: audit.UUIDString(last.ID)}
	}
	if project != "" {
		return rows, next, nil
	}
	allowed := map[string]bool{}
	out := rows[:0]
	for _, r := range rows {
		ok, seen := allowed[r.Project]
		if !seen {
			ok = s.authorize(ctx, actor, authz.ActionRunRead, r.Project, "") == nil
			allowed[r.Project] = ok
		}
		if ok {
			out = append(out, r)
		}
	}
	return out, next, nil
}

// lockedRun locks a run for a write and returns it.
func lockedRun(ctx context.Context, q *db.Queries, id pgtype.UUID) (db.Run, engine.Snapshot, engine.RunState, error) {
	if err := q.LockRun(ctx, id); err != nil {
		return db.Run{}, engine.Snapshot{}, engine.RunState{}, fmt.Errorf("lock run: %w", err)
	}
	row, snap, st, err := engine.Load(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, snap, st, notFound("run " + audit.UUIDString(id))
	}
	if errors.Is(err, engine.ErrCorruptState) {
		return row, snap, st, reject("run/"+audit.UUIDString(id), resource.ReasonConflict, "id",
			"the run's state cannot be read; it is held until repaired (ADR 0067)")
	}
	return row, snap, st, err
}

func record(ctx context.Context, q *db.Queries, run db.Run, actor, action, eventType string, data map[string]any, now time.Time) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	target := "run/" + audit.UUIDString(run.ID)
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: run.OrgID, Time: now, Actor: actor, Action: action, Target: target, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	if err := outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: target, Data: data, Time: now}); err != nil {
		return err
	}
	return engine.Wake(ctx, q, run.ID)
}

// CancelRun asks the engine to cancel a run; repeating it is a no-op.
func (s *Service) CancelRun(ctx context.Context, actor, id, reason string) (View, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return View{}, reject("run", resource.ReasonInvalid, "id", "%v", err)
	}
	if len(reason) > MaxCommentLength {
		return View{}, reject("run", resource.ReasonInvalid, "reason", "must be at most %d characters", MaxCommentLength)
	}
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		row, err := lockedRow(ctx, q, runID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, actor, authz.ActionRunCancel, row.Project, row.TriggeredBy); err != nil {
			return err
		}
		if engine.RunStatus(row.Status).Terminal() || (row.CancelRequestedBy.Valid && !row.HeldAt.Valid) {
			return nil
		}
		if !row.CancelRequestedBy.Valid {
			if _, err := q.RequestRunCancel(ctx, db.RequestRunCancelParams{ID: runID,
				CancelRequestedBy: pgtype.Text{String: actor, Valid: true}, CancelReason: pgtype.Text{String: reason, Valid: reason != ""}}); err != nil {
				return fmt.Errorf("request cancel: %w", err)
			}
		}
		// A held run is released so the engine can cancel it: the cancel
		// path runs before any node is stepped (ADR 0067).
		if _, err := q.ReleaseRun(ctx, runID); err != nil {
			return fmt.Errorf("release held run: %w", err)
		}
		return record(ctx, q, row, actor, "run.cancel", EventRunCancelRequest, map[string]any{"runId": id, "reason": reason}, s.now())
	})
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, runID)
}

// ResumeRun releases a run the engine held (ADR 0067) and wakes it; the
// engine holds it again if it still cannot process it. Resuming a run that
// is not held is a no-op.
func (s *Service) ResumeRun(ctx context.Context, actor, id string) (View, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return View{}, reject("run", resource.ReasonInvalid, "id", "%v", err)
	}
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		row, err := lockedRow(ctx, q, runID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, actor, authz.ActionRunResume, row.Project, row.TriggeredBy); err != nil {
			return err
		}
		released, err := q.ReleaseRun(ctx, runID)
		if err != nil {
			return fmt.Errorf("release held run: %w", err)
		}
		if released == 0 {
			return nil
		}
		return record(ctx, q, row, actor, "run.resume", engine.EventRunResumed,
			map[string]any{"runId": id, "heldReason": row.HeldReason.String}, s.now())
	})
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, runID)
}

// lockedRow locks a run and reads its row alone, so a run whose state
// cannot be decoded can still be cancelled or resumed (ADR 0067).
func lockedRow(ctx context.Context, q *db.Queries, id pgtype.UUID) (db.Run, error) {
	if err := q.LockRun(ctx, id); err != nil {
		return db.Run{}, fmt.Errorf("lock run: %w", err)
	}
	row, err := q.GetRun(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, notFound("run " + audit.UUIDString(id))
	}
	if err != nil {
		return row, fmt.Errorf("load run: %w", err)
	}
	return row, nil
}

// SendSignal delivers a named event to a run (DESIGN §8.2 wait nodes).
func (s *Service) SendSignal(ctx context.Context, actor, idemKey, id, name string, payload map[string]any) (string, error) {
	runID, err := engine.ParseID(id)
	if err != nil {
		return "", reject("run", resource.ReasonInvalid, "run_id", "%v", err)
	}
	if name == "" || len(name) > 128 {
		return "", reject("signal", resource.ReasonInvalid, "name", "must be 1 to 128 characters")
	}
	if payload == nil {
		payload = map[string]any{}
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > MaxPayloadBytes {
		return "", reject("signal", resource.ReasonInvalid, "payload", "must be a JSON object of at most %d bytes", MaxPayloadBytes)
	}
	req, _ := json.Marshal([]any{id, name, payload})
	var sigID pgtype.UUID
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		return idempotent(ctx, q, actor, "SendSignal", idemKey, req, s.now(), &sigID, func() (any, error) {
			row, _, _, err := lockedRun(ctx, q, runID)
			if err != nil {
				return nil, err
			}
			if err := s.authorize(ctx, actor, authz.ActionRunSignal, row.Project, row.TriggeredBy); err != nil {
				return nil, err
			}
			if engine.RunStatus(row.Status).Terminal() {
				return nil, reject("run/"+id, resource.ReasonConflict, "run_id", "run is %s", row.Status)
			}
			sig, err := q.InsertSignal(ctx, db.InsertSignalParams{RunID: runID, Name: name, Payload: raw, SentBy: actor,
				CreatedAt: pgtype.Timestamptz{Time: s.now(), Valid: true}})
			if err != nil {
				return nil, fmt.Errorf("insert signal: %w", err)
			}
			if err := record(ctx, q, row, actor, "run.signal", EventSignalReceived,
				map[string]any{"runId": id, "signal": name, "signalId": audit.UUIDString(sig.ID)}, s.now()); err != nil {
				return nil, err
			}
			return sig.ID, nil
		})
	})
	if err != nil {
		return "", err
	}
	return audit.UUIDString(sigID), nil
}
