package resource

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh/bloomery/internal/policy"
	"github.com/duongbinh/bloomery/internal/store/db"
	api "github.com/duongbinh/bloomery/pkg/resource"
)

// RunInputs is what a new run freezes (DESIGN §6, §10.3): the workflow
// revision and the effective policy down to the Workflow layer.
type RunInputs struct {
	OrgID, ProjectID, WorkflowRevID pgtype.UUID
	WorkflowGeneration              int64
	Workflow                        api.WorkflowSpec
	Project                         api.ProjectSpec
	Layers                          []policy.Layer
	Effective                       policy.Effective
}

// RunInputs reads, with q (the caller's transaction), everything needed to
// start project/workflow. A policy violation in the merged layers rejects the
// run rather than starting it with a clamped policy.
func (s *Service) RunInputs(ctx context.Context, q *db.Queries, project, workflow string) (RunInputs, error) {
	var in RunInputs
	ref := fmt.Sprintf("Workflow project/%s/%s", project, workflow)
	org, err := q.GetLiveOrganization(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, fmt.Errorf("organization: %w", ErrNotFound)
	}
	if err != nil {
		return in, fmt.Errorf("load organization: %w", err)
	}
	in.OrgID = org.ID

	l := &loader{q: q}
	proj, err := q.GetLiveProject(ctx, project)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, fmt.Errorf("project %s: %w", project, ErrNotFound)
	}
	if err != nil {
		return in, fmt.Errorf("load project: %w", err)
	}
	in.ProjectID = proj.ID
	if in.Project, err = api.DecodeSpec[api.ProjectSpec](toObject(proj)); err != nil {
		return in, fmt.Errorf("decode project: %w", err)
	}

	scope := api.Scope{Type: api.ScopeProject, Project: project}.String()
	wf, err := q.GetResource(ctx, db.GetResourceParams{Kind: api.KindWorkflow, Scope: scope, Name: workflow})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && wf.DeletedAt.Valid) {
		return in, fmt.Errorf("workflow %s in project %s: %w", workflow, project, ErrNotFound)
	}
	if err != nil {
		return in, fmt.Errorf("load workflow: %w", err)
	}
	rev, err := q.GetRevision(ctx, db.GetRevisionParams{ResourceID: wf.ID, Generation: wf.Generation})
	if err != nil {
		return in, fmt.Errorf("load workflow revision: %w", err)
	}
	in.WorkflowRevID, in.WorkflowGeneration = rev.ID, wf.Generation
	if in.Workflow, err = api.DecodeSpec[api.WorkflowSpec](toObject(wf)); err != nil {
		return in, fmt.Errorf("decode workflow: %w", err)
	}

	base, err := l.projectLayers(ctx, project)
	if err != nil {
		return in, err
	}
	if in.Layers, err = workflowLayers(base, workflow, in.Workflow, ""); err != nil {
		return in, err
	}
	if in.Effective, err = s.policy.Merge(in.Layers); err != nil {
		return in, fmt.Errorf("merge policy: %w", err)
	}
	if len(in.Effective.Violations) > 0 {
		return in, &AdmissionError{Ref: ref, Reason: ReasonPolicyViolation, Violations: in.Effective.Violations}
	}
	return in, nil
}
