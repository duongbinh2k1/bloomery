package resource

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// McpServer review (ADR 0027): audit action and event type.
const (
	AuditActionMcpApprove = "mcp.approve"
	TypeMcpApproved       = "dev.bloomery.mcp.approved"
)

// McpServerReview is an McpServer with the review state of its current spec.
type McpServerReview struct {
	Scope, Name, Digest string
	Spec                api.McpServerSpec
	// Tools are the pinned tool names, sorted.
	Tools      []string
	State      string // pending or approved
	Author     string
	UpdatedAt  time.Time
	ApprovedBy string
	ApprovedAt time.Time
	// CanApprove: the caller may approve the current spec now.
	CanApprove bool
}

// ApproveMcpServer approves the current spec of an McpServer: by one of its
// owners (or, with none listed, someone who may apply resources at its
// scope) who did not write its current revision.
func (s *Service) ApproveMcpServer(ctx context.Context, actor, scope, name string) (McpServerReview, error) {
	ref := api.KindMcpServer + " " + scope + "/" + name
	var out McpServerReview
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		row, err := q.GetResource(ctx, db.GetResourceParams{Kind: api.KindMcpServer, Scope: scope, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: %w", ref, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("load %s: %w", ref, err)
		}
		r, err := mcpServerReview(ctx, q, row)
		if err != nil {
			return err
		}
		if r.State == SkillApproved {
			out = r
			return nil
		}
		if err := s.mayApprove(ctx, actor, ref, api.KindMcpServer, scope, name, r.Spec.Owners, r.Author, ""); err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		if _, err := q.InsertMcpServerApproval(ctx, db.InsertMcpServerApprovalParams{Scope: scope, Name: name, Digest: r.Digest,
			ApprovedBy: actor, ApprovedAt: pgtype.Timestamptz{Time: now, Valid: true}}); err != nil {
			return fmt.Errorf("approve %s: %w", ref, err)
		}
		r.State, r.ApprovedBy, r.ApprovedAt = SkillApproved, actor, now
		out = r
		data := map[string]any{"scope": scope, "name": name, "digest": r.Digest, "transport": r.Spec.Transport,
			"url": r.Spec.URL, "tools": r.Tools, "author": r.Author}
		return s.event(ctx, q, actor, AuditActionMcpApprove, TypeMcpApproved, ref, data, now)
	})
	return out, err
}

// McpServerReviews lists the McpServers at scope (every scope when empty)
// with the state of their current spec and whether actor may approve it.
func (s *Service) McpServerReviews(ctx context.Context, actor, scope string) ([]McpServerReview, error) {
	q := s.store.Queries()
	var out []McpServerReview
	after := [3]string{}
	for {
		page, err := q.ListResources(ctx, db.ListResourcesParams{Kind: api.KindMcpServer, Scope: scope,
			AfterKind: after[0], AfterScope: after[1], AfterName: after[2], PageSize: MaxPageSize})
		if err != nil {
			return nil, fmt.Errorf("list MCP servers: %w", err)
		}
		for _, row := range page {
			r, err := mcpServerReview(ctx, q, row)
			if err != nil {
				return nil, err
			}
			if r.State != SkillApproved {
				ref := api.KindMcpServer + " " + r.Scope + "/" + r.Name
				err := s.mayApprove(ctx, actor, ref, api.KindMcpServer, r.Scope, r.Name, r.Spec.Owners, r.Author, "")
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
		if len(page) < MaxPageSize {
			return out, nil
		}
		last := page[len(page)-1]
		after = [3]string{last.Kind, last.Scope, last.Name}
	}
}

func mcpServerReview(ctx context.Context, q *db.Queries, row db.Resource) (McpServerReview, error) {
	spec, err := api.DecodeSpec[api.McpServerSpec](toObject(row))
	if err != nil {
		return McpServerReview{}, err
	}
	digest, err := spec.Digest()
	if err != nil {
		return McpServerReview{}, err
	}
	author, err := q.LatestRevisionAuthor(ctx, db.LatestRevisionAuthorParams{Kind: row.Kind, Scope: row.Scope, Name: row.Name})
	if err != nil {
		return McpServerReview{}, fmt.Errorf("load author of MCP server %s/%s: %w", row.Scope, row.Name, err)
	}
	tools := make([]string, 0, len(spec.ToolPins))
	for t := range spec.ToolPins {
		tools = append(tools, t)
	}
	sort.Strings(tools)
	r := McpServerReview{Scope: row.Scope, Name: row.Name, Digest: digest, Spec: spec, Tools: tools,
		State: SkillPending, Author: author, UpdatedAt: row.UpdatedAt.Time}
	a, err := q.GetMcpServerApproval(ctx, db.GetMcpServerApprovalParams{Scope: row.Scope, Name: row.Name, Digest: digest})
	switch {
	case err == nil:
		r.State, r.ApprovedBy, r.ApprovedAt = SkillApproved, a.ApprovedBy, a.ApprovedAt.Time
	case !errors.Is(err, pgx.ErrNoRows):
		return McpServerReview{}, fmt.Errorf("load MCP server approval: %w", err)
	}
	return r, nil
}
