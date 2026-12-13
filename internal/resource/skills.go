package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// Skill review (ADR 0025): audit actions and event types.
const (
	AuditActionSkillPush    = "skill.push"
	AuditActionSkillApprove = "skill.approve"
	TypeSkillPushed         = "dev.bloomery.skill.pushed"
	TypeSkillApproved       = "dev.bloomery.skill.approved"
)

// Skill states.
const (
	SkillPending  = "pending"
	SkillApproved = "approved"
	// SkillAutoApproved: a tier 0 bundle at project scope needs no review.
	SkillAutoApproved = "auto-approved"
)

// SkillReview is a Skill with what the server knows of its current bundle.
type SkillReview struct {
	Scope, Name, Digest, Version string
	// RiskTier is -1 when the bundle was never pushed to this server.
	RiskTier   int
	State      string
	Author     string
	ApprovedBy string
	ApprovedAt time.Time
	Deprecated string
	Sunset     string
	// From the Skill and its bundle, for reviewers.
	Description string
	Owners      []string
	// Origin is spec.source in canonical form, empty for a pushed bundle
	// (ADR 0076).
	Origin    string
	PushedBy  string
	PushedAt  time.Time
	Files     int
	SizeBytes int64
	// CanApprove: the caller may approve the current bundle now.
	CanApprove bool
}

// RecordSkillBundle stores what the server derived from a pushed bundle,
// once per digest, and returns its risk tier.
func (s *Service) RecordSkillBundle(ctx context.Context, actor string, b skill.Bundle) (int, error) {
	return s.recordSkillBundle(ctx, actor, b, "", "")
}

// RecordFetchedSkillBundle is RecordSkillBundle for a bundle the server
// fetched from source (SkillSource.String(); resolved is the commit or
// manifest digest), and records that source so admission accepts Skills
// naming it (ADR 0076). The fetching user is the pusher of a new bundle.
func (s *Service) RecordFetchedSkillBundle(ctx context.Context, actor string, b skill.Bundle, source, resolved string) (int, error) {
	if source == "" {
		return 0, errors.New("record fetched skill bundle: no source")
	}
	return s.recordSkillBundle(ctx, actor, b, source, resolved)
}

// HasSkillBundleSource reports whether the bundle with digest was fetched
// by this server from source.
func (s *Service) HasSkillBundleSource(ctx context.Context, digest, source string) (bool, error) {
	var found bool
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		_, err := q.GetSkillBundleSource(ctx, db.GetSkillBundleSourceParams{Digest: digest, Source: source})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil {
		return false, fmt.Errorf("load skill bundle source: %w", err)
	}
	return found, nil
}

func (s *Service) recordSkillBundle(ctx context.Context, actor string, b skill.Bundle, source, resolved string) (int, error) {
	tier := skill.RiskTier(b)
	now := s.now().UTC().Truncate(time.Microsecond)
	ts := pgtype.Timestamptz{Time: now, Valid: true}
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		n, err := q.InsertSkillBundle(ctx, db.InsertSkillBundleParams{
			Digest: b.Digest, Name: b.Manifest.Name, RiskTier: int32(tier), //nolint:gosec // 0..2
			SizeBytes: int64(len(b.Tar)), Files: int32(len(b.Files)), //nolint:gosec // ≤ skill.MaxFiles
			PushedBy: actor, PushedAt: ts,
		})
		if err != nil {
			return err
		}
		if source != "" {
			m, err := q.InsertSkillBundleSource(ctx, db.InsertSkillBundleSourceParams{Digest: b.Digest, Source: source,
				Resolved: resolved, FetchedBy: actor, FetchedAt: ts})
			if err != nil {
				return err
			}
			n += m
		}
		if n == 0 {
			return nil
		}
		data := map[string]any{"name": b.Manifest.Name, "digest": b.Digest, "riskTier": tier, "files": len(b.Files)}
		if source != "" {
			data["source"], data["resolved"] = source, resolved
		}
		return s.event(ctx, q, actor, AuditActionSkillPush, TypeSkillPushed, "skill/"+b.Manifest.Name+"@"+b.Digest, data, now)
	})
	if err != nil {
		return 0, fmt.Errorf("record skill bundle: %w", err)
	}
	return tier, nil
}

// ApproveSkill approves the current bundle of a Skill. The approver must be
// one of its owners (or, with none listed, someone who may apply resources
// at its scope) and must be neither the bundle's pusher nor the author of
// the Skill's current revision (separation of duties).
func (s *Service) ApproveSkill(ctx context.Context, actor, scope, name string) (SkillReview, error) {
	ref := api.KindSkill + " " + scope + "/" + name
	var out SkillReview
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		row, err := q.GetResource(ctx, db.GetResourceParams{Kind: api.KindSkill, Scope: scope, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: %w", ref, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("load %s: %w", ref, err)
		}
		spec, err := api.DecodeSpec[api.SkillSpec](toObject(row))
		if err != nil {
			return err
		}
		bundle, err := q.GetSkillBundle(ctx, spec.Digest)
		if errors.Is(err, pgx.ErrNoRows) {
			return reject(ref, ReasonInvalid, "spec.digest", "bundle %s was not pushed to this server; push it with `bloomery skill push`", spec.Digest)
		}
		if err != nil {
			return fmt.Errorf("load skill bundle: %w", err)
		}
		author, err := q.LatestRevisionAuthor(ctx, db.LatestRevisionAuthorParams{Kind: api.KindSkill, Scope: scope, Name: name})
		if err != nil {
			return fmt.Errorf("load author of %s: %w", ref, err)
		}
		if err := s.mayApprove(ctx, actor, ref, api.KindSkill, scope, name, spec.Owners, author, bundle.PushedBy); err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		n, err := q.InsertSkillApproval(ctx, db.InsertSkillApprovalParams{Scope: scope, Name: name, Digest: spec.Digest,
			ApprovedBy: actor, ApprovedAt: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return fmt.Errorf("approve %s: %w", ref, err)
		}
		out = review(row, spec, &bundle, author, nil)
		if n == 0 { // already approved: report who did
			a, err := q.GetSkillApproval(ctx, db.GetSkillApprovalParams{Scope: scope, Name: name, Digest: spec.Digest})
			if err != nil {
				return fmt.Errorf("load approval of %s: %w", ref, err)
			}
			out = review(row, spec, &bundle, author, &a)
			return nil
		}
		out.State, out.ApprovedBy, out.ApprovedAt = SkillApproved, actor, now
		data := map[string]any{"scope": scope, "name": name, "digest": spec.Digest, "riskTier": bundle.RiskTier, "author": author}
		return s.event(ctx, q, actor, AuditActionSkillApprove, TypeSkillApproved, ref, data, now)
	})
	return out, err
}

// mayApprove applies the review rules shared by Skills (ADR 0025) and
// McpServers (ADR 0027): an owner (or, with none listed, someone who may
// apply resources at the scope) who neither pushed the content nor wrote
// the resource's current revision.
func (s *Service) mayApprove(ctx context.Context, actor, ref, kind, scope, name string, owners []string, author, pushedBy string) error {
	if actor == author || actor == pushedBy {
		return reject(ref, ReasonForbidden, "", "%s wrote this version; another owner must approve it", actor)
	}
	if len(owners) > 0 {
		owner, err := s.isOwner(ctx, owners, actor)
		if err != nil {
			return err
		}
		if !owner {
			return reject(ref, ReasonForbidden, "spec.owners", "only the owners %v may approve it", owners)
		}
		return nil
	}
	return s.authorize(ctx, actor, authz.ActionResourceApply, ref, authz.Target{Kind: kind, Scope: scope, Name: name})
}

// Owner entries that name a group of people instead of one user (ADR 0025).
const (
	ownerUnitPrefix    = "unit:"    // the admins of a unit, e.g. unit:payments/platform
	ownerProjectPrefix = "project:" // the owners of a project, e.g. project:shop
)

// isOwner reports whether actor is one of owners: listed by name, in a
// listed group (ADR 0043), an admin of a listed unit, or an owner of a
// listed project.
func (s *Service) isOwner(ctx context.Context, owners []string, actor string) (bool, error) {
	sub, err := s.Subject(ctx, actor)
	if err != nil {
		return false, err
	}
	if sub.In(owners) {
		return true, nil
	}
	if !slices.ContainsFunc(owners, func(o string) bool {
		return strings.HasPrefix(o, ownerUnitPrefix) || strings.HasPrefix(o, ownerProjectPrefix)
	}) {
		return false, nil
	}
	dir, err := s.Directory(ctx)
	if err != nil {
		return false, err
	}
	for _, o := range owners {
		switch {
		case strings.HasPrefix(o, ownerUnitPrefix):
			if sub.In(dir.UnitAdmins[strings.TrimPrefix(o, ownerUnitPrefix)]) {
				return true, nil
			}
		case strings.HasPrefix(o, ownerProjectPrefix):
			if sub.In(dir.Projects[strings.TrimPrefix(o, ownerProjectPrefix)].Owners) {
				return true, nil
			}
		}
	}
	return false, nil
}

// SkillReviews lists the Skills at scope (every scope when empty) with the
// state of their current bundle and whether actor may approve it.
func (s *Service) SkillReviews(ctx context.Context, actor, scope string) ([]SkillReview, error) {
	q := s.store.Queries()
	var rows []db.Resource
	after := [3]string{}
	for {
		page, err := q.ListResources(ctx, db.ListResourcesParams{Kind: api.KindSkill, Scope: scope,
			AfterKind: after[0], AfterScope: after[1], AfterName: after[2], PageSize: MaxPageSize})
		if err != nil {
			return nil, fmt.Errorf("list skills: %w", err)
		}
		rows = append(rows, page...)
		if len(page) < MaxPageSize {
			break
		}
		last := page[len(page)-1]
		after = [3]string{last.Kind, last.Scope, last.Name}
	}
	out := make([]SkillReview, 0, len(rows))
	for _, row := range rows {
		r, spec, err := skillReview(ctx, q, row)
		if err != nil {
			return nil, err
		}
		if r.State == SkillPending && r.RiskTier >= 0 {
			ref := api.KindSkill + " " + r.Scope + "/" + r.Name
			err := s.mayApprove(ctx, actor, ref, api.KindSkill, r.Scope, r.Name, spec.Owners, r.Author, r.PushedBy)
			var rej *AdmissionError
			switch {
			case err == nil:
				r.CanApprove = true
			case !errors.As(err, &rej):
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func skillReview(ctx context.Context, q *db.Queries, row db.Resource) (SkillReview, api.SkillSpec, error) {
	spec, err := api.DecodeSpec[api.SkillSpec](toObject(row))
	if err != nil {
		return SkillReview{}, spec, err
	}
	var bundle *db.SkillBundle
	if b, err := q.GetSkillBundle(ctx, spec.Digest); err == nil {
		bundle = &b
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return SkillReview{}, spec, fmt.Errorf("load skill bundle: %w", err)
	}
	author, err := q.LatestRevisionAuthor(ctx, db.LatestRevisionAuthorParams{Kind: row.Kind, Scope: row.Scope, Name: row.Name})
	if err != nil {
		return SkillReview{}, spec, fmt.Errorf("load author of skill %s/%s: %w", row.Scope, row.Name, err)
	}
	var appr *db.SkillApproval
	if a, err := q.GetSkillApproval(ctx, db.GetSkillApprovalParams{Scope: row.Scope, Name: row.Name, Digest: spec.Digest}); err == nil {
		appr = &a
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return SkillReview{}, spec, fmt.Errorf("load skill approval: %w", err)
	}
	return review(row, spec, bundle, author, appr), spec, nil
}

func review(row db.Resource, spec api.SkillSpec, b *db.SkillBundle, author string, a *db.SkillApproval) SkillReview {
	r := SkillReview{Scope: row.Scope, Name: row.Name, Digest: spec.Digest, Version: spec.Version, RiskTier: -1,
		State: SkillPending, Author: author, Deprecated: spec.Deprecated, Sunset: spec.Sunset,
		Description: spec.Description, Owners: spec.Owners}
	if spec.Source != nil {
		r.Origin = spec.Source.String()
	}
	if b != nil {
		r.RiskTier = int(b.RiskTier)
		r.PushedBy, r.PushedAt, r.Files, r.SizeBytes = b.PushedBy, b.PushedAt.Time, int(b.Files), b.SizeBytes
	}
	switch {
	case a != nil:
		r.State, r.ApprovedBy, r.ApprovedAt = SkillApproved, a.ApprovedBy, a.ApprovedAt.Time
	case r.RiskTier == skill.TierInstructions && strings.HasPrefix(row.Scope, "project/"):
		r.State = SkillAutoApproved
	}
	return r
}

// event appends an audit entry and an outbox event in q's transaction.
func (s *Service) event(ctx context.Context, q *db.Queries, actor, action, eventType, subject string, data map[string]any, now time.Time) error {
	org, err := q.GetLiveOrganization(ctx)
	if err != nil {
		return fmt.Errorf("load organization for audit: %w", err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: actor, Action: action, Target: subject, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: subject, Data: data, Time: now})
}
