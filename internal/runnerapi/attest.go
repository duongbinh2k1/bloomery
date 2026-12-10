package runnerapi

import (
	"context"
	"crypto"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// Attestation subject kinds in the attestations table.
const (
	SubjectKindTask = "task"
	SubjectKindNode = "node"
	SubjectKindRun  = "run"
)

// taskAttestation is a verified attestation ready to store.
type taskAttestation struct {
	envelope []byte // canonical JSON of the envelope
	digest   []byte // sha256 of the payload
	keyID    string
}

func rejectAttestation(taskID, format string, args ...any) error {
	return resource.Reject("task/"+taskID, resource.ReasonInvalid, "attestation", format, args...)
}

// checkAttestation verifies a runner's task attestation (DESIGN §19.2): the
// runner's own key signed it, and it states this lease's task, run, JobSpec
// digest, outcome, commit and artifacts.
func checkAttestation(r *Runner, t db.Task, res Result, arts []ArtifactRef) (*taskAttestation, error) {
	tid := audit.UUIDString(t.ID)
	if len(res.Attestation) == 0 {
		return nil, rejectAttestation(tid, "is required")
	}
	var env evidence.Envelope
	if err := json.Unmarshal(res.Attestation, &env); err != nil {
		return nil, rejectAttestation(tid, "not a DSSE envelope: %v", err)
	}
	if _, err := env.VerifySignature(map[string]crypto.PublicKey{r.KeyID: r.PublicKey}); err != nil {
		return nil, rejectAttestation(tid, "not signed by this runner's key: %v", err)
	}
	st, err := evidence.ParseStatement(env)
	if err != nil {
		return nil, rejectAttestation(tid, "%v", err)
	}
	if st.PredicateType != evidence.TaskPredicateType {
		return nil, rejectAttestation(tid, "predicate type %q, want %q", st.PredicateType, evidence.TaskPredicateType)
	}
	var p evidence.TaskPredicate
	if err := json.Unmarshal(st.Predicate, &p); err != nil {
		return nil, rejectAttestation(tid, "predicate: %v", err)
	}
	want := []struct{ field, got, want string }{
		{"taskId", p.TaskID, tid},
		{"runId", p.RunID, audit.UUIDString(t.RunID)},
		{"runnerId", p.RunnerID, audit.UUIDString(r.ID)},
		{"jobspecDigest", p.JobSpecDigest, hex.EncodeToString(t.JobspecDigest)},
		{"isolation", p.Isolation, r.Isolation},
	}
	for _, w := range want {
		if w.got != w.want {
			return nil, rejectAttestation(tid, "predicate %s is %q, want %q", w.field, w.got, w.want)
		}
	}
	if p.Succeeded != res.Succeeded {
		return nil, rejectAttestation(tid, "predicate succeeded=%v does not match the result", p.Succeeded)
	}
	if err := checkSubjects(st.Subject, res.Commit, arts); err != nil {
		return nil, rejectAttestation(tid, "%v", err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("encode attestation: %w", err)
	}
	sum := sha256.Sum256(env.Payload)
	return &taskAttestation{envelope: raw, digest: sum[:], keyID: env.Signatures[0].KeyID}, nil
}

// checkSubjects requires the subjects to be exactly the result's commit and
// artifacts.
func checkSubjects(subjects []evidence.Subject, commit string, arts []ArtifactRef) error {
	var want []string
	if commit != "" {
		want = append(want, evidence.SubjectCommit+"="+commit)
	}
	for _, a := range arts {
		want = append(want, evidence.SubjectArtifact+a.Name+"="+a.SHA256Hex)
	}
	got := make([]string, 0, len(subjects))
	for _, s := range subjects {
		d := s.Digest["sha256"]
		if s.Name == evidence.SubjectCommit {
			d = s.Digest["gitCommit"]
		}
		got = append(got, s.Name+"="+d)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("subjects %v do not match the result %v", got, want)
	}
	return nil
}

// storeAttestation records an attestation in the completion or finish
// transaction; a second one for the same subject is ignored.
func storeAttestation(ctx context.Context, q *db.Queries, run pgtype.UUID, kind string, subject pgtype.UUID,
	predicateType string, envelope, digest []byte, keyID string, now time.Time) error {
	if err := q.InsertAttestation(ctx, db.InsertAttestationParams{RunID: run, SubjectKind: kind, SubjectID: subject,
		PredicateType: predicateType, Envelope: envelope, Digest: digest, KeyID: keyID, CreatedAt: ts(now)}); err != nil {
		return fmt.Errorf("store %s attestation: %w", kind, err)
	}
	return nil
}
