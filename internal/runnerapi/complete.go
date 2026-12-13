package runnerapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/attest"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/checkrules"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/mcp"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/artifact"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/gateway"
)

// artifactKey is where a task's artifact lives in the store.
func artifactKey(t db.Task, p string) string {
	return fmt.Sprintf("runs/%s/tasks/%s/%s", audit.UUIDString(t.RunID), audit.UUIDString(t.ID), p)
}

// cleanArtifactPath accepts workspace-relative paths only.
func cleanArtifactPath(p string) (string, error) {
	c := path.Clean(p)
	if p == "" || path.IsAbs(p) || c != p || c == "." || strings.HasPrefix(c, "../") || c == ".." {
		return "", resource.Reject("artifact", resource.ReasonInvalid, "path", "must be a clean workspace-relative path: %q", p)
	}
	return c, artifact.ValidateKey(c)
}

// UploadArtifact stores one artifact for a leased task.
func (s *Service) UploadArtifact(ctx context.Context, r Runner, taskID, leaseID, p string, sum, content []byte) (string, error) {
	if s.artifacts == nil {
		return "", errors.New("no artifact store is configured")
	}
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return "", err
	}
	clean, err := cleanArtifactPath(p)
	if err != nil {
		return "", err
	}
	if len(content) > MaxArtifactBytes {
		return "", resource.Reject("artifact", resource.ReasonInvalid, "content", "artifacts are limited to %d bytes in v0.1", MaxArtifactBytes)
	}
	got := sha256.Sum256(content)
	if !bytes.Equal(got[:], sum) {
		return "", resource.Reject("artifact", resource.ReasonInvalid, "sha256", "does not match the content")
	}
	obj, err := s.artifacts.Put(ctx, artifactKey(t, clean), bytes.NewReader(content))
	if err != nil {
		return "", fmt.Errorf("store artifact: %w", err)
	}
	return obj.URI, nil
}

// FetchSkillBundle returns the bundle with digest if the leased task's
// JobSpec names it (ADR 0025): a runner reads only what its task needs.
func (s *Service) FetchSkillBundle(ctx context.Context, r Runner, taskID, leaseID, digest string) ([]byte, error) {
	if s.artifacts == nil {
		return nil, errors.New("no artifact store is configured")
	}
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return nil, err
	}
	var spec struct {
		Agent *struct {
			Skills []struct {
				Digest string `json:"digest"`
			} `json:"skills"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return nil, fmt.Errorf("decode jobspec: %w", err)
	}
	named := false
	if spec.Agent != nil {
		for _, sk := range spec.Agent.Skills {
			named = named || (sk.Digest != "" && sk.Digest == digest)
		}
	}
	if !named {
		return nil, resource.Reject("skill", resource.ReasonForbidden, "digest", "the task's JobSpec does not name skill bundle %s", digest)
	}
	b, err := skills.NewStore(s.artifacts).Get(ctx, digest)
	if errors.Is(err, skills.ErrNotFound) {
		return nil, fmt.Errorf("skill bundle %s: %w", digest, resource.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return b.Tar, nil
}

// FetchCheckRules returns the check rules bundle with digest if the leased
// task's JobSpec names it in verify.rules (ADR 0050) or verify.holdouts
// (ADR 0058).
func (s *Service) FetchCheckRules(ctx context.Context, r Runner, taskID, leaseID, digest string) ([]byte, error) {
	if s.artifacts == nil {
		return nil, errors.New("no artifact store is configured")
	}
	t, err := leased(ctx, s.store.Queries(), &r, taskID, leaseID)
	if err != nil {
		return nil, err
	}
	var spec struct {
		Verify *struct {
			Rules []struct {
				Digest string `json:"digest"`
			} `json:"rules"`
			Holdouts []struct {
				Digest string `json:"digest"`
			} `json:"holdouts"`
		} `json:"verify"`
	}
	if err := json.Unmarshal(t.Jobspec, &spec); err != nil {
		return nil, fmt.Errorf("decode jobspec: %w", err)
	}
	named := false
	if spec.Verify != nil {
		for _, r := range spec.Verify.Rules {
			named = named || (r.Digest != "" && r.Digest == digest)
		}
		for _, h := range spec.Verify.Holdouts {
			named = named || (h.Digest != "" && h.Digest == digest)
		}
	}
	if !named {
		return nil, resource.Reject("checkRules", resource.ReasonForbidden, "digest", "the task's JobSpec does not name check rules %s", digest)
	}
	data, err := checkrules.NewStore(s.artifacts).Get(ctx, digest)
	if errors.Is(err, checkrules.ErrNotFound) {
		return nil, fmt.Errorf("check rules %s: %w", digest, resource.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ArtifactRef is an uploaded artifact named in a result.
type ArtifactRef struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	SHA256    []byte `json:"-"`
	SHA256Hex string `json:"sha256"`
	Size      int64  `json:"size"`
	MediaType string `json:"mediaType"`
	uri       string
}

// Usage is the harness-reported usage.
type Usage struct {
	InputTokens  int64   `json:"inputTokens"`
	OutputTokens int64   `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
}

// Result is a task outcome.
type Result struct {
	Succeeded    bool
	ErrorCode    string
	ErrorMessage string
	Commit       string
	Branch       string
	Outputs      map[string]any
	Artifacts    []ArtifactRef
	Usage        Usage
	StartedAt    time.Time
	FinishedAt   time.Time
	ReusedCommit bool
	// Attestation is the runner's signed task attestation (DSSE JSON).
	// Required from runners; server-run actions have none.
	Attestation []byte
	// Lessons the agent proposes (ADR 0026); recorded only when the task
	// succeeded, and only if its node allows them.
	Lessons []knowledge.Proposal
	// ProtectedChanges are protected paths changed under review (ADR
	// 0040); the node waits for approval.
	ProtectedChanges []string
	// review is ProtectedChanges checked against the leased JobSpec.
	review *engine.ProtectedReview
	// Changes are what the task's commits changed, as attested (ADR 0046).
	Changes *evidence.Changes
}

// verifyArtifacts checks each named artifact is in the store with the
// stated hash and size, before the completion transaction.
func (s *Service) verifyArtifacts(ctx context.Context, t db.Task, refs []ArtifactRef) ([]ArtifactRef, error) {
	out := make([]ArtifactRef, 0, len(refs))
	for _, a := range refs {
		clean, err := cleanArtifactPath(a.Path)
		if err != nil {
			return nil, err
		}
		if s.artifacts == nil {
			return nil, errors.New("no artifact store is configured")
		}
		rc, err := s.artifacts.Get(ctx, artifactKey(t, clean))
		if errors.Is(err, artifact.ErrNotFound) {
			return nil, resource.Reject("task", resource.ReasonInvalid, "result.artifacts", "artifact %s was not uploaded", clean)
		}
		if err != nil {
			return nil, fmt.Errorf("read artifact: %w", err)
		}
		h := sha256.New()
		n, err := io.Copy(h, rc)
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("read artifact: %w", err)
		}
		if !bytes.Equal(h.Sum(nil), a.SHA256) || n != a.Size {
			return nil, resource.Reject("task", resource.ReasonInvalid, "result.artifacts", "artifact %s does not match its sha256 or size", clean)
		}
		a.Path, a.SHA256Hex = clean, hex.EncodeToString(a.SHA256)
		if a.Name == "" {
			a.Name = path.Base(clean)
		}
		if a.MediaType == "" {
			a.MediaType = "application/octet-stream"
		}
		a.uri = "artifact://" + artifactKey(t, clean)
		out = append(out, a)
	}
	return out, nil
}

// extraFn runs inside the completion transaction (the action worker records
// merge requests there).
type extraFn func(ctx context.Context, q *db.Queries, t db.Task, now time.Time) error

// Complete records a runner's result. A retry with the same lease and key
// returns the recorded status.
func (s *Service) Complete(ctx context.Context, r Runner, taskID, leaseID, key string, digest []byte, res Result) (string, error) {
	return s.complete(ctx, &r, taskID, leaseID, key, digest, res, nil)
}

func (s *Service) complete(ctx context.Context, r *Runner, taskID, leaseID, key string, digest []byte, res Result, extra extraFn) (string, error) {
	if key == "" || len(key) > 255 {
		return "", resource.Reject("task/"+taskID, resource.ReasonInvalid, "idempotency_key", "must be 1-255 characters")
	}
	tid, err := parseID("task_id", taskID)
	if err != nil {
		return "", err
	}
	lid, err := parseID("lease_id", leaseID)
	if err != nil {
		return "", err
	}
	first, err := s.store.Queries().GetTask(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("task %s: %w", taskID, resource.ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("load task: %w", err)
	}
	if replay, ok := replayed(first, r, lid, key); ok {
		return replay, nil
	}
	if !holds(first, r, lid) {
		return "", ErrLeaseLost
	}
	if !bytes.Equal(first.JobspecDigest, digest) {
		return "", resource.Reject("task/"+taskID, resource.ReasonInvalid, "jobspec_digest", "does not match the leased JobSpec")
	}
	arts, err := s.verifyArtifacts(ctx, first, res.Artifacts)
	if err != nil {
		return "", err
	}
	if !res.Succeeded {
		res.Lessons, res.ProtectedChanges, res.Changes = nil, nil, nil
	}
	if err := checkChanges(res.Changes); err != nil {
		return "", err
	}
	if err := s.checkLessons(first, res.Lessons); err != nil {
		return "", err
	}
	if res.review, err = protectedReview(first, res.ProtectedChanges); err != nil {
		return "", err
	}
	var att *taskAttestation
	if r != nil {
		if att, err = checkAttestation(r, first, res, arts); err != nil {
			return "", err
		}
	}
	gwUsage, err := s.gatewayUsage(ctx, first)
	if err != nil {
		return "", err
	}
	var status string
	var done *db.Task // set when this call recorded the result
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockRun(ctx, first.RunID); err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		t, err := q.GetTaskForUpdate(ctx, tid)
		if err != nil {
			return fmt.Errorf("load task: %w", err)
		}
		if replay, ok := replayed(t, r, lid, key); ok {
			status = replay
			return nil
		}
		if !holds(t, r, lid) {
			return ErrLeaseLost
		}
		status, err = s.record(ctx, q, r, t, key, res, gwUsage, arts, att, extra)
		done = &t
		return err
	})
	if err != nil {
		return "", err
	}
	if done != nil {
		taskSpan(ctx, *done, r, status, res)
	}
	if first.GatewayKeyID.Valid {
		s.revokeKey(ctx, first, first.GatewayKeyID.String)
	}
	s.revokeTaskSCMTokens(ctx, first)
	return status, nil
}

// gatewayUsage reads what the task's key spent, when the gateway's figures
// are authoritative (DESIGN §16.2); nil otherwise.
func (s *Service) gatewayUsage(ctx context.Context, t db.Task) (*gateway.Usage, error) {
	gw := s.opts.Gateway
	if gw == nil || !t.GatewayKeyID.Valid || !gw.Info().AuthoritativeUsage {
		return nil, nil
	}
	u, err := gw.Usage(ctx, t.GatewayKeyID.String)
	if err != nil {
		return nil, fmt.Errorf("read gateway usage: %w", err)
	}
	return &u, nil
}

// replayed reports a CompleteTask retry of an already recorded result.
func replayed(t db.Task, r *Runner, lid pgtype.UUID, key string) (string, bool) {
	if t.LeaseID != lid || !t.CompleteKey.Valid || t.CompleteKey.String != key {
		return "", false
	}
	if (r == nil && t.RunnerID.Valid) || (r != nil && t.RunnerID != r.ID) {
		return "", false
	}
	return t.Status, true
}

func (s *Service) record(ctx context.Context, q *db.Queries, r *Runner, t db.Task, key string, res Result, gwUsage *gateway.Usage, arts []ArtifactRef, att *taskAttestation, extra extraFn) (string, error) {
	now := s.now()
	status := string(engine.TaskSucceeded)
	var errJSON []byte
	if !res.Succeeded {
		status = string(engine.TaskFailed)
		code := res.ErrorCode
		if code == "" {
			code = engine.ErrCodeTaskFailed
		}
		var err error
		if errJSON, err = json.Marshal(engine.Error{Code: code, Message: res.ErrorMessage}); err != nil {
			return "", fmt.Errorf("encode error: %w", err)
		}
	}
	outputs := res.Outputs
	if outputs == nil {
		outputs = map[string]any{}
	}
	result := map[string]any{
		"outputs": outputs, "commit": res.Commit, "branch": res.Branch, "artifacts": arts,
		"usage": res.Usage, "startedAt": res.StartedAt, "finishedAt": res.FinishedAt, "reusedCommit": res.ReusedCommit,
	}
	if res.review != nil {
		result["protectedReview"] = res.review
	}
	if res.Changes != nil {
		result["changes"] = res.Changes
	}
	costUSD := res.Usage.CostUSD
	if gwUsage != nil {
		result["gatewayUsage"] = gwUsage
		costUSD = gwUsage.SpendUSD
	}
	resJSON, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("encode result: %w", err)
	}
	cost, err := usd(costUSD)
	if err != nil {
		return "", err
	}
	row, err := q.CompleteTask(ctx, db.CompleteTaskParams{Status: status, Result: resJSON, Error: errJSON, CostUsd: cost,
		CompleteKey: pgtype.Text{String: key, Valid: true}, Now: ts(now), ID: t.ID, LeaseID: t.LeaseID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrLeaseLost
	}
	if err != nil {
		return "", fmt.Errorf("complete task: %w", err)
	}
	if err := rollUpCost(ctx, q, row, cost); err != nil {
		return "", err
	}
	if gwUsage != nil {
		if err := s.chargeKey(ctx, q, row.GatewayKeyID.String, cost, now); err != nil {
			return "", err
		}
	}
	for _, a := range arts {
		if _, err := q.InsertArtifact(ctx, db.InsertArtifactParams{RunID: row.RunID, NodeID: row.NodeID, TaskID: row.ID,
			Name: a.Name, Path: a.Path, Sha256: a.SHA256, Size: a.Size, StoreUri: a.uri, MediaType: a.MediaType,
			CreatedAt: ts(now)}); err != nil {
			return "", fmt.Errorf("insert artifact %s: %w", a.Path, err)
		}
	}
	if att != nil {
		if err := storeAttestation(ctx, q, row.RunID, attest.SubjectKindTask, row.ID, evidence.TaskPredicateType,
			att.envelope, att.digest, att.keyID, now); err != nil {
			return "", err
		}
	}
	if extra != nil {
		if err := extra(ctx, q, row, now); err != nil {
			return "", err
		}
	}
	run, err := runFor(ctx, q, row)
	if err != nil {
		return "", err
	}
	if err := s.proposeLessons(ctx, q, row, run, res.Lessons, now); err != nil {
		return "", err
	}
	actor, event := serverActor, EventTaskCompleted
	if r != nil {
		actor = r.actor()
	}
	if !res.Succeeded {
		event = EventTaskFailed
	}
	tid := audit.UUIDString(row.ID)
	data := map[string]any{"taskId": tid, "runId": audit.UUIDString(row.RunID), "status": status,
		"commit": res.Commit, "artifacts": len(arts), "costUsd": costUSD, "reusedCommit": res.ReusedCommit}
	if !res.Succeeded {
		data["error"] = res.ErrorMessage
	}
	if err := auditEvent(ctx, q, run.OrgID, actor, "task.complete", "task/"+tid, event, data, now); err != nil {
		return "", err
	}
	if err := branchMoved(ctx, q, row, outputs, now); err != nil {
		return "", err
	}
	if !res.Succeeded && res.ErrorCode == mcp.TaskErrorPinMismatch {
		if err := pinMismatch(ctx, q, run.OrgID, actor, row, res.ErrorMessage, now); err != nil {
			return "", err
		}
	}
	return status, engine.Wake(ctx, q, row.RunID, now)
}

// chargeKey records what the completing lease's key was charged. The
// figure is provisional while the gateway may still record spend; the
// settler reads the key again then (ADR 0066, ADR 0069).
func (s *Service) chargeKey(ctx context.Context, q *db.Queries, keyID string, cost pgtype.Numeric, now time.Time) error {
	var settles pgtype.Timestamptz
	if d := s.opts.Gateway.Info().UsageDelay; d > 0 {
		settles = ts(now.Add(d))
	}
	if err := q.ChargeGatewayKey(ctx, db.ChargeGatewayKeyParams{ChargedUsd: cost, Now: ts(now), SettlesAt: settles, KeyID: keyID}); err != nil {
		return fmt.Errorf("charge gateway key: %w", err)
	}
	return nil
}

// usd encodes a cost in dollars, to the micro-dollar; negative is zero.
func usd(v float64) (pgtype.Numeric, error) {
	return signedUSD(max(v, 0))
}

// signedUSD is v as numeric, for a difference that may be negative.
func signedUSD(v float64) (pgtype.Numeric, error) {
	var n pgtype.Numeric
	if err := n.Scan(fmt.Sprintf("%.6f", v)); err != nil {
		return n, fmt.Errorf("encode cost: %w", err)
	}
	return n, nil
}

// rollUpCost adds a task's charge to its node, its run, and every parent
// run with the subflow node that started its child (DESIGN §16.2, ADR
// 0044), in the completion transaction.
func rollUpCost(ctx context.Context, q *db.Queries, t db.Task, cost pgtype.Numeric) error {
	node := t.NodeID
	for run, depth := t.RunID, 0; run.Valid; depth++ {
		if depth > maxRunDepth {
			return fmt.Errorf("add run cost: run %s nests deeper than %d", audit.UUIDString(t.RunID), maxRunDepth)
		}
		if err := q.AddNodeCost(ctx, db.AddNodeCostParams{CostUsd: cost, ID: node}); err != nil {
			return fmt.Errorf("add node cost: %w", err)
		}
		parent, err := q.AddRunCost(ctx, db.AddRunCostParams{CostUsd: cost, ID: run})
		if err != nil {
			return fmt.Errorf("add run cost: %w", err)
		}
		run, node = parent.ParentRunID, parent.ParentNodeID
	}
	return nil
}

// maxRunDepth bounds the parent chain walk; subflows nest at most
// api.MaxSubflowDepth levels (ADR 0044).
const maxRunDepth = 64
