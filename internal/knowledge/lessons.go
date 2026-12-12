package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// LessonsConnector is the builtin connector of KnowledgeSources that serve
// the approved lessons of their own scope (ADR 0026 step D). It reads the
// server's own data, so it needs no configuration.
const LessonsConnector = "lessons"

// Lesson states.
const (
	LessonPending  = "pending"
	LessonApproved = "approved"
	LessonRejected = "rejected"
)

// Bounds of lesson listing and decisions.
const (
	MaxLessonList     = 200
	MaxLessonComment  = 1000
	lessonDocIDPrefix = "lesson-"
)

// Audit actions and events of lessons.
const (
	AuditActionLessonPropose = "knowledge.lesson.propose"
	AuditActionLessonDecide  = "knowledge.lesson.decide"
	EventLessonProposed      = "dev.bloomery.knowledge.lesson.proposed"
	EventLessonApproved      = "dev.bloomery.knowledge.lesson.approved"
	EventLessonRejected      = "dev.bloomery.knowledge.lesson.rejected"
)

// Proposal is one lesson an agent proposes.
type Proposal = api.LessonProposal

// ProposingTask is the task the proposals come from, with what its JobSpec
// allows.
type ProposingTask struct {
	Project   string
	Principal string // the run's triggered_by
	RunID     pgtype.UUID
	TaskID    pgtype.UUID
	NodeKey   string
	Max       int
	AppliesTo []string
}

// Propose records an agent's lessons as pending, in the caller's
// transaction (the one that completes the task). Each targets an absolute
// scope resolved from the run's project.
func (s *Service) Propose(ctx context.Context, q *db.Queries, t ProposingTask, ls []Proposal, now time.Time) error {
	if len(ls) == 0 {
		return nil
	}
	ref := "project/" + t.Project
	if err := api.CheckLessons(ls, t.Max, t.AppliesTo); err != nil {
		return resource.Reject(ref, resource.ReasonInvalid, "lessons", "%v", err)
	}
	dir, err := s.resources.Directory(ctx)
	if err != nil {
		return err
	}
	p, ok := dir.Projects[t.Project]
	if !ok {
		return fmt.Errorf("project %s: %w", t.Project, resource.ErrNotFound)
	}
	for _, l := range ls {
		title, body := strings.TrimSpace(l.Title), strings.TrimSpace(l.Body)
		scope := lessonScope(t.Project, p.UnitPath, l.Target())
		id, err := q.InsertKnowledgeLesson(ctx, db.InsertKnowledgeLessonParams{Scope: scope, Project: t.Project, RunID: t.RunID,
			TaskID: t.TaskID, NodeKey: t.NodeKey, ProposedBy: t.Principal, Title: title, Body: body,
			Digest: lessonDigest(title, body), Now: ts(now)})
		if err != nil {
			return fmt.Errorf("insert lesson: %w", err)
		}
		lid := audit.UUIDString(id)
		if err := record(ctx, q, t.Principal, AuditActionLessonPropose, EventLessonProposed, "lesson/"+lid, map[string]any{
			"id": lid, "scope": scope, "project": t.Project, "runId": audit.UUIDString(t.RunID),
			"taskId": audit.UUIDString(t.TaskID), "nodeKey": t.NodeKey, "title": title}, now); err != nil {
			return err
		}
	}
	return nil
}

// lessonScope resolves a relative target: unit is the project's unit, or
// the organization for a project directly under it.
func lessonScope(project string, unitPath []string, target string) string {
	switch target {
	case api.LessonOrg:
		return "org"
	case api.LessonUnit:
		if len(unitPath) == 0 {
			return "org"
		}
		return "unit/" + strings.Join(unitPath, "/")
	}
	return "project/" + project
}

// lessonDigest is what a reviewer approves: the title and the body.
func lessonDigest(title, body string) string {
	sum := sha256.Sum256([]byte(title + "\n\n" + body))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Lesson is a proposed lesson and its decision.
type Lesson struct {
	ID, Scope, Project, RunID, TaskID, NodeKey string
	ProposedBy, Title, Body, Digest, State     string
	DecidedBy, Comment                         string
	CreatedAt, DecidedAt                       time.Time // DecidedAt is zero while pending
	// CanDecide says whether the caller may approve or reject it.
	CanDecide bool
}

// LessonFilter narrows a listing; empty fields match any.
type LessonFilter struct {
	State string
	Scope string
}

// Lessons lists lessons, newest first, that actor may see: those it may
// decide and those of projects it may run in.
func (s *Service) Lessons(ctx context.Context, actor string, f LessonFilter) ([]Lesson, error) {
	if f.State != "" && !slices.Contains([]string{LessonPending, LessonApproved, LessonRejected}, f.State) {
		return nil, resource.Reject("lessons", resource.ReasonInvalid, "state", "one of pending, approved, rejected")
	}
	rows, err := s.store.Queries().ListKnowledgeLessons(ctx, db.ListKnowledgeLessonsParams{State: f.State, Scope: f.Scope, MaxRows: MaxLessonList})
	if err != nil {
		return nil, fmt.Errorf("list lessons: %w", err)
	}
	type key struct{ scope, project, proposer string }
	decide, member := map[key]bool{}, map[string]bool{}
	out := make([]Lesson, 0, len(rows))
	for _, r := range rows {
		k := key{r.Scope, r.Project, r.ProposedBy}
		can, ok := decide[k]
		if !ok {
			err := s.mayDecide(ctx, actor, r)
			if err != nil && !isRejection(err) {
				return nil, err
			}
			can = err == nil
			decide[k] = can
		}
		sees, ok := member[r.Project]
		if !ok {
			d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionRunStart, authz.Target{Kind: "Run", Scope: "project/" + r.Project})
			if err != nil {
				return nil, fmt.Errorf("authorize %s: %w", authz.ActionRunStart, err)
			}
			sees = d.Allowed
			member[r.Project] = sees
		}
		if !can && !sees {
			continue
		}
		l := toLesson(r)
		l.CanDecide = can && r.State != LessonRejected
		out = append(out, l)
	}
	return out, nil
}

func isRejection(err error) bool {
	var rej *resource.AdmissionError
	return errors.As(err, &rej)
}

func toLesson(r db.KnowledgeLesson) Lesson {
	l := Lesson{ID: audit.UUIDString(r.ID), Scope: r.Scope, Project: r.Project, RunID: audit.UUIDString(r.RunID),
		TaskID: audit.UUIDString(r.TaskID), NodeKey: r.NodeKey, ProposedBy: r.ProposedBy, Title: r.Title, Body: r.Body,
		Digest: r.Digest, State: r.State, DecidedBy: r.DecidedBy, Comment: r.Comment, CreatedAt: r.CreatedAt.Time}
	if r.DecidedAt.Valid {
		l.DecidedAt = r.DecidedAt.Time
	}
	return l
}

// mayDecide: someone who may manage knowledge sources at the lesson's
// scope; for a lesson shared beyond its project, not the person the agent
// worked for (separation of duties).
func (s *Service) mayDecide(ctx context.Context, actor string, r db.KnowledgeLesson) error {
	ref := "lesson/" + audit.UUIDString(r.ID)
	if actor == r.ProposedBy && r.Scope != "project/"+r.Project {
		return resource.Reject(ref, resource.ReasonForbidden, "", "the agent proposed it for %s's run; another owner of %s must decide", actor, r.Scope)
	}
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionResourceApply, authz.Target{Kind: api.KindKnowledgeSource, Scope: r.Scope})
	if err != nil {
		return fmt.Errorf("authorize %s: %w", authz.ActionResourceApply, err)
	}
	if !d.Allowed {
		return resource.Reject(ref, resource.ReasonForbidden, "", "%s may not decide lessons for %s: %s", actor, r.Scope, d.Reason)
	}
	return nil
}

// DecideLesson approves or rejects a lesson. Rejecting an approved lesson
// withdraws it; a rejected lesson stays rejected. Deciding a lesson again
// the same way changes nothing. The lessons sources of its scope are
// synced right away.
func (s *Service) DecideLesson(ctx context.Context, actor, id string, approve bool, comment string) (Lesson, error) {
	ref := "lesson/" + id
	var lid pgtype.UUID
	if err := lid.Scan(id); err != nil {
		return Lesson{}, resource.Reject(ref, resource.ReasonInvalid, "id", "not a lesson id")
	}
	if len(comment) > MaxLessonComment {
		return Lesson{}, resource.Reject(ref, resource.ReasonInvalid, "comment", "at most %d bytes", MaxLessonComment)
	}
	state, event := LessonRejected, EventLessonRejected
	if approve {
		state, event = LessonApproved, EventLessonApproved
	}
	var out Lesson
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		r, err := q.GetKnowledgeLessonForUpdate(ctx, lid)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: %w", ref, resource.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("load %s: %w", ref, err)
		}
		if err := s.mayDecide(ctx, actor, r); err != nil {
			return err
		}
		switch r.State {
		case state:
			out = toLesson(r)
			return nil
		case LessonRejected:
			return resource.Reject(ref, resource.ReasonInvalid, "", "the lesson was rejected; it cannot be approved now")
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		if err := q.DecideKnowledgeLesson(ctx, db.DecideKnowledgeLessonParams{ID: lid, State: state, DecidedBy: actor,
			Comment: comment, Now: ts(now)}); err != nil {
			return fmt.Errorf("decide %s: %w", ref, err)
		}
		if err := q.RequestLessonSyncs(ctx, db.RequestLessonSyncsParams{Scope: r.Scope, Now: ts(now)}); err != nil {
			return fmt.Errorf("request lesson syncs: %w", err)
		}
		previous := r.State
		r.State, r.DecidedBy, r.Comment, r.DecidedAt = state, actor, comment, ts(now)
		out = toLesson(r)
		return record(ctx, q, actor, AuditActionLessonDecide, event, ref, map[string]any{"id": id, "scope": r.Scope,
			"state": state, "previous": previous, "digest": r.Digest, "comment": comment}, now)
	})
	if err == nil {
		out.CanDecide = out.State != LessonRejected
	}
	return out, err
}

// lessonChanges is what a lessons source at scope serves: every approved
// lesson of that scope, as one Markdown document each.
func (s *Service) lessonChanges(ctx context.Context, scope string) (pk.Changes, error) {
	rows, err := s.store.Queries().ListApprovedLessons(ctx, db.ListApprovedLessonsParams{Scope: scope, MaxRows: pk.MaxDocuments})
	if err != nil {
		return pk.Changes{}, fmt.Errorf("list approved lessons: %w", err)
	}
	docs := make([]pk.Document, len(rows))
	for i, r := range rows {
		text := fmt.Sprintf("# %s\n\n%s\n\n_Lesson from project %s, run %s; approved by %s on %s._\n", r.Title, r.Body,
			r.Project, audit.UUIDString(r.RunID), r.DecidedBy, r.DecidedAt.Time.UTC().Format(time.DateOnly))
		docs[i] = pk.Document{ID: lessonDocIDPrefix + audit.UUIDString(r.ID), Version: r.Digest, Title: r.Title, Text: text}
	}
	return pk.Changes{Documents: docs, Complete: true, Cursor: pk.ListingCursor(docs)}, nil
}
