// Package attest signs the server's node and run attestations (DESIGN
// §19.2) in the engine's transaction, and assembles evidence bundles.
package attest

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/signer"
)

// Attestation subject kinds in the attestations table.
const (
	SubjectKindTask = "task"
	SubjectKindNode = "node"
	SubjectKindRun  = "run"
)

// Attester signs node attestations when nodes finish and the run
// attestation when the run finishes. It implements engine.Attester.
type Attester struct {
	signer signer.Signer
}

var _ engine.Attester = (*Attester)(nil)

// New returns an attester signing with s.
func New(s signer.Signer) *Attester { return &Attester{signer: s} }

// RegisterKey records the server's public key so bundles carry it after
// a rotation.
func (a *Attester) RegisterKey(ctx context.Context, q *db.Queries, now time.Time) error {
	der, err := x509.MarshalPKIXPublicKey(a.signer.PublicKey())
	if err != nil {
		return fmt.Errorf("encode server key: %w", err)
	}
	if err := q.UpsertServerKey(ctx, db.UpsertServerKeyParams{KeyID: a.signer.KeyID(), PublicKey: der,
		CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
		return fmt.Errorf("register server key: %w", err)
	}
	return nil
}

// AfterApply implements engine.Attester: every node the decision finished,
// then the run if it ended.
func (a *Attester) AfterApply(ctx context.Context, q *db.Queries, run db.Run, d engine.Decision, now time.Time) error {
	finished := map[string]bool{}
	for _, t := range d.Transitions {
		if t.Finish {
			finished[t.NodeID] = true
		}
	}
	runEnds := d.RunTransition != nil && d.RunTransition.To.Terminal()
	if len(finished) == 0 && !runEnds {
		return nil
	}
	nodes, err := q.ListNodes(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest: list nodes: %w", err)
	}
	for _, n := range nodes {
		if finished[audit.UUIDString(n.ID)] {
			if err := a.node(ctx, q, run, n, now); err != nil {
				return err
			}
		}
	}
	if !runEnds {
		return nil
	}
	run.Status = string(d.RunTransition.To)
	return a.run(ctx, q, run, nodes, now)
}

func (a *Attester) sign(ctx context.Context, q *db.Queries, run db.Run, kind string, subject pgtype.UUID,
	ptype string, subjects []evidence.Subject, p any, now time.Time) error {
	st, err := evidence.NewStatement(ptype, subjects, p)
	if err != nil {
		return err
	}
	env, err := evidence.SignStatement(ctx, a.signer, st)
	if err != nil {
		return fmt.Errorf("attest %s: %w", kind, err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("attest %s: %w", kind, err)
	}
	sum := sha256.Sum256(env.Payload)
	if err := q.InsertAttestation(ctx, db.InsertAttestationParams{RunID: run.ID, SubjectKind: kind, SubjectID: subject,
		PredicateType: ptype, Envelope: raw, Digest: sum[:], KeyID: a.signer.KeyID(),
		CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
		return fmt.Errorf("store %s attestation: %w", kind, err)
	}
	return nil
}

func itemIndex(n db.NodeInstance) *int {
	if !n.ItemIndex.Valid {
		return nil
	}
	i := int(n.ItemIndex.Int32)
	return &i
}

// node signs a node attestation: its tasks' attestations as subjects,
// approvals, the effective policy digest and cost.
func (a *Attester) node(ctx context.Context, q *db.Queries, run db.Run, n db.NodeInstance, now time.Time) error {
	atts, err := q.ListRunAttestations(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest node: %w", err)
	}
	tasks, err := q.ListTasks(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest node: %w", err)
	}
	ofNode := map[pgtype.UUID]bool{}
	for _, t := range tasks {
		if t.NodeID == n.ID {
			ofNode[t.ID] = true
		}
	}
	var subjects []evidence.Subject
	for _, at := range atts {
		if at.SubjectKind == SubjectKindTask && ofNode[at.SubjectID] {
			subjects = append(subjects, evidence.Subject{Name: evidence.SubjectTask + audit.UUIDString(at.SubjectID),
				Digest: map[string]string{"sha256": hex.EncodeToString(at.Digest)}})
		}
	}
	approvals, err := q.ListApprovals(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest node: %w", err)
	}
	p := evidence.NodePredicate{RunID: audit.UUIDString(run.ID), NodeKey: n.NodeKey, Visit: int(n.Visit), ItemIndex: itemIndex(n), Status: n.Status,
		Approvals: []evidence.Approval{}, CostUSD: float(n.CostUsd), FinishedAt: now.UTC()}
	for _, ap := range approvals {
		if ap.NodeID == n.ID {
			p.Approvals = append(p.Approvals, evidence.Approval{User: ap.UserID, Decision: ap.Decision, At: ap.CreatedAt.Time.UTC()})
		}
	}
	if p.EffectivePolicyDigest, err = policyDigest(run.Snapshot); err != nil {
		return err
	}
	return a.sign(ctx, q, run, SubjectKindNode, n.ID, evidence.NodePredicateType, subjects, p, now)
}

// run signs the run attestation: node attestations, the final commit and
// merge requests as subjects.
func (a *Attester) run(ctx context.Context, q *db.Queries, run db.Run, nodes []db.NodeInstance, now time.Time) error {
	atts, err := q.ListRunAttestations(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest run: %w", err)
	}
	byID := map[pgtype.UUID]db.NodeInstance{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	var subjects []evidence.Subject
	for _, at := range atts {
		if n, ok := byID[at.SubjectID]; ok && at.SubjectKind == SubjectKindNode {
			subjects = append(subjects, evidence.Subject{Name: evidence.SubjectNode + evidence.NodeIDOf(n.NodeKey, int(n.Visit), itemIndex(n)),
				Digest: map[string]string{"sha256": hex.EncodeToString(at.Digest)}})
		}
	}
	commit, err := finalCommit(ctx, q, run.ID)
	if err != nil {
		return err
	}
	if commit != "" {
		subjects = append(subjects, evidence.Subject{Name: evidence.SubjectCommit, Digest: map[string]string{"gitCommit": commit}})
	}
	mrs, err := q.ListMergeRequests(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("attest run: %w", err)
	}
	for _, mr := range mrs {
		subjects = append(subjects, evidence.Subject{Name: evidence.SubjectMR + mr.Provider + "/" + mr.ExternalID,
			Digest: map[string]string{"gitCommit": mr.SourceSha}})
	}
	var snap struct {
		Workflow string `json:"workflow"`
		Source   string `json:"source"`
	}
	if err := json.Unmarshal(run.Snapshot, &snap); err != nil {
		return fmt.Errorf("attest run: snapshot: %w", err)
	}
	digest, err := jcsDigest(run.Snapshot)
	if err != nil {
		return err
	}
	p := evidence.RunPredicate{RunID: audit.UUIDString(run.ID), Workflow: snap.Workflow,
		WorkflowRevision: audit.UUIDString(run.WorkflowRevID), SnapshotDigest: digest, Source: snap.Source, Outcome: run.Status,
		CostUSD: float(run.CostUsd), FinishedAt: now.UTC()}
	return a.sign(ctx, q, run, SubjectKindRun, run.ID, evidence.RunPredicateType, subjects, p, now)
}

// finalCommit is the newest commit a succeeded task of the run produced.
func finalCommit(ctx context.Context, q *db.Queries, run pgtype.UUID) (string, error) {
	tasks, err := q.ListTasks(ctx, run)
	if err != nil {
		return "", fmt.Errorf("attest run: %w", err)
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].FinishedAt.Time.Before(tasks[j].FinishedAt.Time) })
	commit := ""
	for _, t := range tasks {
		if t.Status != string(engine.TaskSucceeded) || len(t.Result) == 0 {
			continue
		}
		var r struct {
			Commit string `json:"commit"`
		}
		if json.Unmarshal(t.Result, &r) == nil && r.Commit != "" {
			commit = r.Commit
		}
	}
	return commit, nil
}

func policyDigest(snapshot []byte) (string, error) {
	var s struct {
		Policy json.RawMessage `json:"policy"`
	}
	if err := json.Unmarshal(snapshot, &s); err != nil {
		return "", fmt.Errorf("attest: snapshot: %w", err)
	}
	if len(s.Policy) == 0 {
		s.Policy = json.RawMessage("{}")
	}
	return jcsDigest(s.Policy)
}

func jcsDigest(raw []byte) (string, error) {
	c, err := jcs.Transform(raw)
	if err != nil {
		return "", fmt.Errorf("attest: canonicalize: %w", err)
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:]), nil
}

func float(n pgtype.Numeric) float64 {
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}
