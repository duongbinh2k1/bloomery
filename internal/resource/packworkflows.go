package resource

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// SourceProject marks a workflow defined in the project itself.
const SourceProject = "project"

// ResolvedWorkflow is a workflow a project can run: its own, or one shipped
// in one of its packs (ADR 0031).
type ResolvedWorkflow struct {
	Name string
	Spec api.WorkflowSpec
	// Source is SourceProject, or "pack/<name>@<version>".
	Source string
	// Generation is that of the resource defining the workflow: the
	// Workflow, or the Pack that ships it.
	Generation int64
	resourceID pgtype.UUID
	// pack is the name of the pack shipping the workflow, if any.
	pack string
}

// revision returns the immutable revision the workflow was read from.
func (w ResolvedWorkflow) revision(ctx context.Context, q *db.Queries) (pgtype.UUID, error) {
	rev, err := q.GetRevision(ctx, db.GetRevisionParams{ResourceID: w.resourceID, Generation: w.Generation})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load revision of workflow %s: %w", w.Name, err)
	}
	return rev.ID, nil
}

// projectWorkflows resolves what project can run: its own workflows first,
// then those of its packs in spec.packs order. A name seen earlier shadows
// later ones, so a project overrides a pack workflow by defining its own.
// With name set, only that workflow is resolved.
func (l *loader) projectWorkflows(ctx context.Context, project string, spec api.ProjectSpec, name string) ([]ResolvedWorkflow, error) {
	scope := api.Scope{Type: api.ScopeProject, Project: project}
	rows, err := l.projectWorkflowRows(ctx, scope.String(), name)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []ResolvedWorkflow
	for _, row := range rows {
		wf, err := api.DecodeSpec[api.WorkflowSpec](toObject(row))
		if err != nil {
			return nil, fmt.Errorf("decode workflow %s: %w", row.Name, err)
		}
		seen[row.Name] = true
		out = append(out, ResolvedWorkflow{Name: row.Name, Spec: wf, Source: SourceProject, Generation: row.Generation, resourceID: row.ID})
	}
	for _, use := range spec.Packs {
		row, err := l.findVisibleRow(ctx, scope, api.KindPack, use.Name)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue // reported by Project admission
		}
		pack, err := api.DecodeSpec[api.PackSpec](toObject(*row))
		if err != nil {
			return nil, fmt.Errorf("decode pack %s: %w", use.Name, err)
		}
		for _, w := range pack.Workflows {
			if seen[w.Name] || (name != "" && w.Name != name) {
				continue
			}
			seen[w.Name] = true
			out = append(out, ResolvedWorkflow{Name: w.Name, Spec: w.Spec, Source: packSource(use.Name, pack.Version),
				Generation: row.Generation, resourceID: row.ID, pack: use.Name})
		}
	}
	return out, nil
}

// projectWorkflow resolves one workflow of project; nil if there is none.
func (l *loader) projectWorkflow(ctx context.Context, project string, spec api.ProjectSpec, name string) (*ResolvedWorkflow, error) {
	found, err := l.projectWorkflows(ctx, project, spec, name)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// unmappedRoles lists the roles a pack workflow names in runBy or approvers
// that the project neither has as a job role nor maps from that pack. Nobody
// could run or approve those nodes.
func (w ResolvedWorkflow) unmappedRoles(proj api.ProjectSpec) []string {
	if w.pack == "" {
		return nil
	}
	var mapping map[string]string
	for _, use := range proj.Packs {
		if use.Name == w.pack {
			mapping = use.RoleMapping
		}
	}
	var out []string
	check := func(role string) {
		if role == "" || slices.Contains(out, role) {
			return
		}
		if _, ok := proj.JobRoles[role]; ok {
			return
		}
		if _, ok := mapping[role]; !ok {
			out = append(out, role)
		}
	}
	for _, n := range workflowNodes(w.Spec) {
		check(n.RunBy)
		if n.Approvers != nil {
			check(n.Approvers.Role)
		}
	}
	slices.Sort(out)
	return out
}

func packSource(name, version string) string { return fmt.Sprintf("pack/%s@%s", name, version) }

// SourcePack returns the pack named in a workflow source, or "" for a
// project workflow.
func SourcePack(source string) string {
	rest, ok := strings.CutPrefix(source, "pack/")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "@")
	return name
}

// projectWorkflowRows returns the live Workflow resources at scope, or only
// the one named name.
func (l *loader) projectWorkflowRows(ctx context.Context, scope, name string) ([]db.Resource, error) {
	if name != "" {
		row, err := l.q.GetResource(ctx, db.GetResourceParams{Kind: api.KindWorkflow, Scope: scope, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("load workflow %s/%s: %w", scope, name, err)
		}
		return []db.Resource{row}, nil
	}
	var out []db.Resource
	after := [3]string{}
	for {
		page, err := l.q.ListResources(ctx, db.ListResourcesParams{Kind: api.KindWorkflow, Scope: scope,
			AfterKind: after[0], AfterScope: after[1], AfterName: after[2], PageSize: MaxPageSize})
		if err != nil {
			return nil, fmt.Errorf("list workflows of %s: %w", scope, err)
		}
		out = append(out, page...)
		if len(page) < MaxPageSize {
			return out, nil
		}
		last := page[len(page)-1]
		after = [3]string{last.Kind, last.Scope, last.Name}
	}
}

// findVisibleRow is findVisible returning the stored row.
func (l *loader) findVisibleRow(ctx context.Context, s api.Scope, kind, name string) (*db.Resource, error) {
	scopes, err := l.visibleScopes(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		row, err := l.q.GetResource(ctx, db.GetResourceParams{Kind: kind, Scope: sc, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load %s %s/%s: %w", kind, sc, name, err)
		}
		return &row, nil
	}
	return nil, nil
}

// ListWorkflows returns the workflows project can run (ADR 0031): its own
// in name order, then each pack's in the order the pack lists them.
func (s *Service) ListWorkflows(ctx context.Context, project string) ([]ResolvedWorkflow, error) {
	l := &loader{q: s.store.Queries()}
	spec, err := l.projectSpec(ctx, project)
	if err != nil {
		return nil, err
	}
	return l.projectWorkflows(ctx, project, spec, "")
}

// projectSpec loads and decodes a live project.
func (l *loader) projectSpec(ctx context.Context, project string) (api.ProjectSpec, error) {
	proj, err := l.project(ctx, project)
	if err != nil {
		return api.ProjectSpec{}, err
	}
	if proj == nil {
		return api.ProjectSpec{}, fmt.Errorf("project %s: %w", project, ErrNotFound)
	}
	return api.DecodeSpec[api.ProjectSpec](*proj)
}
