package resource

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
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
	// Referenced resources, nearest visible scope first (ADR 0012).
	AgentProfiles    map[string]api.AgentProfileSpec
	SandboxTemplates map[string]api.SandboxTemplateSpec
	DataPlans        map[string]api.DataPlanSpec
	// Skills are the bundle digests of the skills the agent profiles list,
	// by name (ADR 0025).
	Skills map[string]string
	// ArtifactTypes are the artifact contracts of the project's packs, by
	// name (DESIGN §17.3); `produces` entries resolve against them.
	ArtifactTypes map[string]api.ArtifactType
}

// NeedsRepo reports whether the workflow touches the repository: agent,
// script, foreach and action nodes do; approval-only workflows do not.
func NeedsRepo(wf api.WorkflowSpec) bool {
	for _, n := range wf.Nodes {
		switch n.Type {
		case api.NodeAgent, api.NodeScript, api.NodeForeach, api.NodeAction:
			return true
		}
	}
	return false
}

// workflowNodes lists the workflow's nodes and foreach templates.
func workflowNodes(wf api.WorkflowSpec) []api.Node {
	var out []api.Node
	for _, key := range sortedMapKeys(wf.Nodes) {
		n := wf.Nodes[key]
		out = append(out, n)
		for t := n.Template; t != nil; t = t.Template {
			out = append(out, *t)
		}
	}
	return out
}

// referenced loads every AgentProfile, SandboxTemplate and DataPlan the
// workflow names, as visible from the project.
func (l *loader) referenced(ctx context.Context, project, ref string, wf api.WorkflowSpec, in *RunInputs) error {
	in.AgentProfiles = map[string]api.AgentProfileSpec{}
	in.SandboxTemplates = map[string]api.SandboxTemplateSpec{}
	in.DataPlans = map[string]api.DataPlanSpec{}
	in.Skills = map[string]string{}
	scope := api.Scope{Type: api.ScopeProject, Project: project}
	find := func(kind, name string) (api.Object, error) {
		obj, err := l.findVisible(ctx, scope, kind, name)
		if err != nil {
			return api.Object{}, fmt.Errorf("load %s %s: %w", kind, name, err)
		}
		if obj == nil {
			return api.Object{}, &AdmissionError{Ref: ref,
				Reason: ReasonReferenceNotFound, Problems: []Problem{{Message: fmt.Sprintf("%s %q is not visible from project %s", kind, name, project)}}}
		}
		return *obj, nil
	}
	for _, n := range workflowNodes(wf) {
		if _, done := in.AgentProfiles[n.Agent]; n.Agent != "" && !done {
			obj, err := find(api.KindAgentProfile, n.Agent)
			if err != nil {
				return err
			}
			if in.AgentProfiles[n.Agent], err = api.DecodeSpec[api.AgentProfileSpec](obj); err != nil {
				return fmt.Errorf("decode agent profile %s: %w", n.Agent, err)
			}
		}
		if err := l.skills(in, find, n.Agent); err != nil {
			return err
		}
		if _, done := in.SandboxTemplates[n.Sandbox]; n.Sandbox != "" && !done {
			obj, err := find(api.KindSandboxTemplate, n.Sandbox)
			if err != nil {
				return err
			}
			if in.SandboxTemplates[n.Sandbox], err = api.DecodeSpec[api.SandboxTemplateSpec](obj); err != nil {
				return fmt.Errorf("decode sandbox template %s: %w", n.Sandbox, err)
			}
		}
		if _, done := in.DataPlans[n.DataPlan]; n.DataPlan != "" && !done {
			obj, err := find(api.KindDataPlan, n.DataPlan)
			if err != nil {
				return err
			}
			if in.DataPlans[n.DataPlan], err = api.DecodeSpec[api.DataPlanSpec](obj); err != nil {
				return fmt.Errorf("decode data plan %s: %w", n.DataPlan, err)
			}
		}
	}
	return nil
}

// skills freezes the bundle digest of every skill the agent profile lists.
func (l *loader) skills(in *RunInputs, find func(kind, name string) (api.Object, error), agent string) error {
	prof, ok := in.AgentProfiles[agent]
	if !ok {
		return nil
	}
	for _, name := range prof.Skills {
		if _, done := in.Skills[name]; done {
			continue
		}
		obj, err := find(api.KindSkill, name)
		if err != nil {
			return err
		}
		spec, err := api.DecodeSpec[api.SkillSpec](obj)
		if err != nil {
			return fmt.Errorf("decode skill %s: %w", name, err)
		}
		if spec.Digest == "" {
			return &AdmissionError{Ref: obj.Ref(), Reason: ReasonInvalid,
				Problems: []Problem{{Message: fmt.Sprintf("skill %q has no bundle digest; push it with `bloomery skill push`", name)}}}
		}
		in.Skills[name] = spec.Digest
	}
	return nil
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
	if err := l.referenced(ctx, project, ref, in.Workflow, &in); err != nil {
		return in, err
	}
	if in.ArtifactTypes, err = l.artifactTypes(ctx, project, in.Project); err != nil {
		return in, err
	}
	return in, nil
}

// artifactTypes collects the artifact types of the project's packs; the
// first pack listed wins a name clash.
func (l *loader) artifactTypes(ctx context.Context, project string, spec api.ProjectSpec) (map[string]api.ArtifactType, error) {
	out := map[string]api.ArtifactType{}
	scope := api.Scope{Type: api.ScopeProject, Project: project}
	for _, use := range spec.Packs {
		pack, err := l.findVisible(ctx, scope, api.KindPack, use.Name)
		if err != nil {
			return nil, fmt.Errorf("load pack %s: %w", use.Name, err)
		}
		if pack == nil {
			continue // reported by Project admission
		}
		pspec, err := api.DecodeSpec[api.PackSpec](*pack)
		if err != nil {
			return nil, fmt.Errorf("decode pack %s: %w", use.Name, err)
		}
		for _, at := range pspec.ArtifactTypes {
			if _, ok := out[at.Name]; !ok {
				out[at.Name] = at
			}
		}
	}
	return out, nil
}
