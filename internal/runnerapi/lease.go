package runnerapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

// Event types emitted by the runner protocol.
const (
	EventTaskLeased    = "dev.bloomery.task.leased"
	EventTaskCompleted = "dev.bloomery.task.completed"
	EventTaskFailed    = "dev.bloomery.task.failed"
)

func auditEvent(ctx context.Context, q *db.Queries, org pgtype.UUID, actor, action, target, eventType string, data map[string]any, now time.Time) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org, Time: now, Actor: actor, Action: action, Target: target, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: target, Data: data, Time: now})
}

// RegisterInput is what a new runner sends.
type RegisterInput struct {
	JoinToken string
	Name      string
	PublicKey []byte // PKIX DER, Ed25519
	Labels    []string
	Harnesses []string
	Provider  string
	Isolation string
	OS, Arch  string
	Version   string
}

// Registered is the result of Register.
type Registered struct {
	RunnerID   string
	Credential string
	Pool       string
}

// Register exchanges a join token for a runner credential (DESIGN §12.1).
func (s *Service) Register(ctx context.Context, in RegisterInput) (Registered, error) {
	if in.Name == "" || len(in.Name) > 128 {
		return Registered{}, resource.Reject("runner", resource.ReasonInvalid, "name", "must be 1-128 characters")
	}
	pub, err := x509.ParsePKIXPublicKey(in.PublicKey)
	if err != nil {
		return Registered{}, resource.Reject("runner", resource.ReasonInvalid, "public_key", "not a PKIX public key: %v", err)
	}
	if _, ok := pub.(ed25519.PublicKey); !ok {
		return Registered{}, resource.Reject("runner", resource.ReasonInvalid, "public_key", "want Ed25519, got %T", pub)
	}
	keyID, err := signer.KeyIDOf(pub)
	if err != nil {
		return Registered{}, err
	}
	iso := sandbox.Isolation(in.Isolation)
	if iso.Rank() == 0 {
		return Registered{}, resource.Reject("runner", resource.ReasonInvalid, "capabilities.isolation", "unknown isolation %q", in.Isolation)
	}
	caps, err := json.Marshal(map[string]any{"harnesses": in.Harnesses, "sandboxProvider": in.Provider,
		"isolation": in.Isolation, "os": in.OS, "arch": in.Arch, "version": in.Version})
	if err != nil {
		return Registered{}, fmt.Errorf("encode capabilities: %w", err)
	}
	cred, credHash := newSecret(credentialPrefix)
	id := newID()
	now := s.now()
	var pool string
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		tok, err := q.ClaimJoinToken(ctx, db.ClaimJoinTokenParams{Now: ts(now), RunnerID: id, TokenHash: hashSecret(in.JoinToken)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthenticated
		}
		if err != nil {
			return fmt.Errorf("claim join token: %w", err)
		}
		pool = tok.Pool
		if _, err := q.InsertRunner(ctx, db.InsertRunnerParams{ID: id, Name: in.Name, Pool: pool, PublicKey: in.PublicKey,
			KeyID: keyID, CredentialHash: credHash, Labels: nonNil(in.Labels), Harnesses: nonNil(in.Harnesses),
			Isolation: in.Isolation, IsolationRank: int32(iso.Rank()), Capabilities: caps, CreatedAt: ts(now)}); err != nil {
			return fmt.Errorf("insert runner: %w", err)
		}
		org, err := orgID(ctx, q)
		if err != nil {
			return err
		}
		rid := audit.UUIDString(id)
		return auditEvent(ctx, q, org, "runner/"+rid, "runner.register", "runner/"+rid, "dev.bloomery.runner.registered",
			map[string]any{"name": in.Name, "pool": pool, "keyId": keyID, "isolation": in.Isolation, "harnesses": in.Harnesses}, now)
	})
	if err != nil {
		return Registered{}, err
	}
	s.log.InfoContext(ctx, "runner registered", "runner_id", audit.UUIDString(id), "name", in.Name, "pool", pool)
	return Registered{RunnerID: audit.UUIDString(id), Credential: cred, Pool: pool}, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Lease is a leased task as handed to a runner.
type Lease struct {
	Task      db.Task
	LeaseID   string
	ExpiresAt time.Time
	SCMToken  scm.Token
	// GatewayKey is the task's model key; zero when the gateway issues none.
	GatewayKey  gateway.Key
	JobSpec     []byte
	JobSpecHash []byte
}

// claimer leases tasks for a runner or for the server's action worker.
type claimer struct {
	pool      string
	kinds     []string
	labels    []string
	harnesses []string
	rank      int
	runnerID  pgtype.UUID // invalid for the server
}

// tryLease leases the oldest matching task. It takes the run lock without
// waiting, so it never deadlocks with a reconcile holding the run (ADR 0010);
// a busy run is skipped this round.
func (s *Service) tryLease(ctx context.Context, c claimer) (*db.Task, error) {
	skip := []pgtype.UUID{}
	for range maxSkipsPerLeaseLoop {
		var leased *db.Task
		busy := false
		err := s.store.InTx(ctx, func(q *db.Queries) error {
			next, err := q.NextQueuedTask(ctx, db.NextQueuedTaskParams{Pool: c.pool, Kinds: c.kinds, Labels: nonNil(c.labels),
				Harnesses: nonNil(c.harnesses), IsolationRank: int32(c.rank), Skip: skip})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("find queued task: %w", err)
			}
			locked, err := q.TryLockRun(ctx, next.RunID)
			if err != nil {
				return fmt.Errorf("lock run: %w", err)
			}
			if !locked {
				busy = true
				skip = append(skip, next.ID)
				return nil
			}
			now := s.now()
			t, err := q.LeaseTask(ctx, db.LeaseTaskParams{RunnerID: c.runnerID, LeaseID: newID(),
				ExpiresAt: ts(now.Add(s.opts.Lease)), Now: ts(now), ID: next.ID})
			if err != nil {
				return fmt.Errorf("lease task: %w", err)
			}
			run, err := q.GetRun(ctx, t.RunID)
			if err != nil {
				return fmt.Errorf("load run: %w", err)
			}
			actor := serverActor
			if c.runnerID.Valid {
				actor = "runner/" + audit.UUIDString(c.runnerID)
			}
			tid := audit.UUIDString(t.ID)
			if err := auditEvent(ctx, q, run.OrgID, actor, "task.lease", "task/"+tid, EventTaskLeased,
				map[string]any{"taskId": tid, "runId": audit.UUIDString(t.RunID), "leaseCount": t.LeaseCount}, now); err != nil {
				return err
			}
			leased = &t
			return nil
		})
		if err != nil || leased != nil || !busy {
			return leased, err
		}
	}
	return nil, nil
}

// Lease waits up to wait for a task the runner can run.
func (s *Service) Lease(ctx context.Context, r Runner, wait time.Duration) (*Lease, error) {
	wait = min(max(wait, 0), MaxWait)
	deadline := time.Now().Add(wait)
	_ = s.store.Queries().TouchRunner(ctx, db.TouchRunnerParams{ID: r.ID, LastSeenAt: ts(s.now())})
	c := claimer{pool: r.Pool, kinds: strings.Split(runnerKinds, ","), labels: r.Labels, harnesses: r.Harnesses, rank: r.IsolationRank, runnerID: r.ID}
	for {
		t, err := s.tryLease(ctx, c)
		if err != nil {
			return nil, err
		}
		if t != nil {
			return s.lease(ctx, *t)
		}
		if time.Now().Add(s.opts.PollInterval).After(deadline) {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil //nolint:nilerr // a client that gave up gets an empty answer
		case <-time.After(s.opts.PollInterval):
		}
	}
}

// lease adds credentials, issued after the lease committed: a token that
// fails to issue only costs the lease, which expires and is re-leased.
func (s *Service) lease(ctx context.Context, t db.Task) (*Lease, error) {
	var spec struct {
		Repo struct {
			Provider string `json:"provider"`
			URL      string `json:"url"`
			PushRef  string `json:"pushRef"`
		} `json:"repo"`
		Agent *struct {
			Model string `json:"model"`
		} `json:"agent"`
		Budget struct {
			MaxUSD float64 `json:"maxUsd"`
		} `json:"budget"`
	}
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return nil, fmt.Errorf("decode jobspec: %w", err)
	}
	// jsonb does not keep bytes: hand out the canonical form the digest covers.
	canon, err := jcs.Transform(t.Jobspec)
	if err != nil {
		return nil, fmt.Errorf("canonicalize jobspec: %w", err)
	}
	if sum := sha256.Sum256(canon); !bytes.Equal(sum[:], t.JobspecDigest) {
		return nil, fmt.Errorf("task %s: stored jobspec does not match its digest", audit.UUIDString(t.ID))
	}
	l := &Lease{Task: t, LeaseID: audit.UUIDString(t.LeaseID), ExpiresAt: t.LeaseExpiresAt.Time,
		JobSpec: canon, JobSpecHash: t.JobspecDigest}
	if spec.Agent != nil {
		var spent *budgetSpentError
		err := s.issueGatewayKey(ctx, l, spec.Agent.Model, spec.Budget.MaxUSD)
		if errors.As(err, &spent) {
			return nil, s.failSpentTask(ctx, t, spent)
		}
		if err != nil {
			return nil, err
		}
	}
	if spec.Repo.Provider != "" && s.scm != nil {
		p, err := s.scm(spec.Repo.Provider)
		if err != nil {
			return nil, fmt.Errorf("scm provider %s: %w", spec.Repo.Provider, err)
		}
		if l.SCMToken, err = p.IssueToken(ctx, scm.RepoRef{Provider: spec.Repo.Provider, URL: spec.Repo.URL},
			scm.TokenScope{PushPrefix: spec.Repo.PushRef, TTL: time.Hour}); err != nil {
			return nil, fmt.Errorf("issue scm token: %w", err)
		}
	}
	return l, nil
}

// issueGatewayKey gives an agent task its own model key, capped at what
// the JobSpec's budget leaves after the task's earlier leases (ADR 0069),
// and remembers the key's id on the task. The previous lease's key, if
// any, is revoked. It returns a *budgetSpentError when nothing is left.
func (s *Service) issueGatewayKey(ctx context.Context, l *Lease, model string, maxUSD float64) error {
	gw := s.opts.Gateway
	if gw == nil {
		return nil
	}
	if maxUSD > 0 {
		spent, err := s.spentByEarlierLeases(ctx, gw, l.Task.ID)
		if err != nil {
			return err
		}
		if spent >= maxUSD {
			return &budgetSpentError{SpentUSD: spent, MaxUSD: maxUSD}
		}
		maxUSD -= spent
	}
	req := gateway.KeyRequest{TaskID: audit.UUIDString(l.Task.ID), RunID: audit.UUIDString(l.Task.RunID),
		MaxBudgetUSD: maxUSD, TTL: time.Until(l.ExpiresAt) + time.Hour}
	if model != "" {
		req.Models = []string{model}
	}
	k, err := gw.IssueKey(ctx, req)
	if err != nil {
		return fmt.Errorf("issue gateway key: %w", err)
	}
	if k.ID == "" {
		return nil
	}
	expires := k.ExpiresAt
	if expires.IsZero() {
		expires = s.now().Add(req.TTL)
	}
	if err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.InsertGatewayKey(ctx, db.InsertGatewayKeyParams{KeyID: k.ID, TaskID: l.Task.ID,
			LeaseID: l.Task.LeaseID, Now: ts(s.now()), ExpiresAt: ts(expires)}); err != nil {
			return err
		}
		return q.SetTaskGatewayKey(ctx, db.SetTaskGatewayKeyParams{
			KeyID: pgtype.Text{String: k.ID, Valid: true}, ID: l.Task.ID, LeaseID: l.Task.LeaseID})
	}); err != nil {
		_ = gw.RevokeKey(ctx, k.ID) // untracked: revoke it now
		return fmt.Errorf("record gateway key: %w", err)
	}
	if old := l.Task.GatewayKeyID; old.Valid && old.String != k.ID {
		s.revokeKey(ctx, l.Task, old.String)
	}
	l.GatewayKey = k
	return nil
}

// revokeKey revokes a gateway key now, logging a failure: the upkeep loop
// tries again (ADR 0068).
func (s *Service) revokeKey(ctx context.Context, t db.Task, keyID string) {
	if s.opts.Gateway == nil || keyID == "" {
		return
	}
	if err := s.revoke(ctx, s.opts.Gateway, keyID); err != nil {
		s.log.WarnContext(ctx, "revoke gateway key", "task_id", audit.UUIDString(t.ID), "run_id", audit.UUIDString(t.RunID), "error", err)
	}
}

// leased loads a task and checks the caller holds its live lease.
func leased(ctx context.Context, q *db.Queries, r *Runner, taskID, leaseID string) (db.Task, error) {
	tid, err := parseID("task_id", taskID)
	if err != nil {
		return db.Task{}, err
	}
	lid, err := parseID("lease_id", leaseID)
	if err != nil {
		return db.Task{}, err
	}
	t, err := q.GetTask(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, fmt.Errorf("task %s: %w", taskID, resource.ErrNotFound)
	}
	if err != nil {
		return t, fmt.Errorf("load task: %w", err)
	}
	if !holds(t, r, lid) {
		return t, ErrLeaseLost
	}
	return t, nil
}

func holds(t db.Task, r *Runner, lid pgtype.UUID) bool {
	if t.LeaseID != lid || !slices.Contains([]string{"leased", "running"}, t.Status) {
		return false
	}
	if r == nil {
		return !t.RunnerID.Valid
	}
	return t.RunnerID == r.ID
}

// Heartbeat extends a live lease.
func (s *Service) Heartbeat(ctx context.Context, r Runner, taskID, leaseID string) (time.Time, error) {
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return time.Time{}, err
	}
	now := s.now()
	row, err := s.store.Queries().HeartbeatTask(ctx, db.HeartbeatTaskParams{ExpiresAt: ts(now.Add(s.opts.Lease)),
		ID: t.ID, LeaseID: t.LeaseID, Now: ts(now)})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrLeaseLost
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("heartbeat: %w", err)
	}
	_ = s.store.Queries().TouchRunner(ctx, db.TouchRunnerParams{ID: r.ID, LastSeenAt: ts(now)})
	return row.LeaseExpiresAt.Time, nil
}

// LogChunk is one piece of task output.
type LogChunk struct {
	Seq    int64
	Stream string
	Data   []byte
}

// AppendLogs stores log chunks up to the per-task cap.
func (s *Service) AppendLogs(ctx context.Context, r Runner, taskID, leaseID string, chunks []LogChunk) (bool, error) {
	q := s.store.Queries()
	t, err := leased(ctx, q, &r, taskID, leaseID)
	if err != nil {
		return false, err
	}
	stats, err := q.TaskLogBytes(ctx, t.ID)
	if err != nil {
		return false, fmt.Errorf("log size: %w", err)
	}
	size := stats.Bytes
	for _, c := range chunks {
		if c.Seq <= 0 || !slices.Contains([]string{"stdout", "stderr", "system"}, c.Stream) {
			return false, resource.Reject("task/"+taskID, resource.ReasonInvalid, "chunks", "seq must be positive and stream stdout, stderr or system")
		}
		if size+int64(len(c.Data)) > s.opts.MaxLogBytes {
			return true, nil
		}
		if err := q.InsertTaskLog(ctx, db.InsertTaskLogParams{TaskID: t.ID, Seq: c.Seq, Stream: c.Stream, Data: c.Data, CreatedAt: ts(s.now())}); err != nil {
			return false, fmt.Errorf("insert log: %w", err)
		}
		size += int64(len(c.Data))
	}
	return false, nil
}

// TaskLogs returns log chunks after seq, for the CLI and tests.
func (s *Service) TaskLogs(ctx context.Context, taskID pgtype.UUID, after int64, limit int32) ([]db.TaskLog, error) {
	rows, err := s.store.Queries().ListTaskLogs(ctx, db.ListTaskLogsParams{TaskID: taskID, Seq: after, Limit: limit})
	if err != nil {
		return nil, fmt.Errorf("list task logs: %w", err)
	}
	return rows, nil
}

// runFor loads the run a task belongs to, for audit.
func runFor(ctx context.Context, q *db.Queries, t db.Task) (db.Run, error) {
	run, err := q.GetRun(ctx, t.RunID)
	if err != nil {
		return run, fmt.Errorf("load run: %w", err)
	}
	return run, nil
}
