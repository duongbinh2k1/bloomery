package resource

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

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
	// WorkflowSource is SourceProject or the pack that ships the workflow,
	// as "pack/<name>@<version>" (ADR 0031).
	WorkflowSource string
	Workflow       api.WorkflowSpec
	Project        api.ProjectSpec
	Layers         []policy.Layer
	Effective      policy.Effective
	// Referenced resources, nearest visible scope first (ADR 0012).
	AgentProfiles    map[string]api.AgentProfileSpec
	SandboxTemplates map[string]api.SandboxTemplateSpec
	DataPlans        map[string]api.DataPlanSpec
	// Skills are the bundle digests of the skills the agent profiles list,
	// by name (ADR 0025).
	Skills map[string]api.FrozenSkill
	// McpServers are the MCP servers the agent profiles list, by name.
	McpServers map[string]api.McpServerSpec
	// Warnings are worth showing whoever starts the run (deprecated skills).
	Warnings []string
	// ArtifactTypes are the artifact contracts of the project's packs, by
	// name (DESIGN §17.3); `produces` entries resolve against them.
	ArtifactTypes map[string]api.ArtifactType
	// CheckRules are the rule bundle digests of the project's packs, by
	// pack name (ADR 0050).
	CheckRules map[string]string
	// Holdouts are the holdout checks of the project's packs, by pack name
	// (ADR 0058).
	Holdouts map[string]api.Holdout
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
	in.Skills = map[string]api.FrozenSkill{}
	in.McpServers = map[string]api.McpServerSpec{}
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
		if err := l.skills(ctx, in, project, ref, n.Agent); err != nil {
			return err
		}
		for _, name := range in.AgentProfiles[n.Agent].McpServers {
			if _, done := in.McpServers[name]; done {
				continue
			}
			obj, err := find(api.KindMcpServer, name)
			if err != nil {
				return err
			}
			spec, err := api.DecodeSpec[api.McpServerSpec](obj)
			if err != nil {
				return fmt.Errorf("decode MCP server %s: %w", name, err)
			}
			if err := l.mcpServerApproved(ctx, ref, obj.Metadata.Scope, name, spec); err != nil {
				return err
			}
			in.McpServers[name] = spec
		}
		if err := l.sandboxTemplate(ctx, in, scope, n, find); err != nil {
			return err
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

// sandboxTemplate freezes the SandboxTemplate the node names. An optional
// one the project does not see is left out of the snapshot, so the node
// runs in the runner's default sandbox, and the run says so (ADR 0079).
func (l *loader) sandboxTemplate(ctx context.Context, in *RunInputs, scope api.Scope, n api.Node,
	find func(kind, name string) (api.Object, error)) error {
	if _, done := in.SandboxTemplates[n.Sandbox]; n.Sandbox == "" || done {
		return nil
	}
	if n.SandboxOptional {
		obj, err := l.findVisible(ctx, scope, api.KindSandboxTemplate, n.Sandbox)
		if err != nil {
			return fmt.Errorf("load %s %s: %w", api.KindSandboxTemplate, n.Sandbox, err)
		}
		if obj == nil {
			warn := fmt.Sprintf("SandboxTemplate %q is not visible from project %s: nodes that name it as optional run in the runner's default sandbox",
				n.Sandbox, scope.Project)
			if !slices.Contains(in.Warnings, warn) {
				in.Warnings = append(in.Warnings, warn)
			}
			return nil
		}
	}
	obj, err := find(api.KindSandboxTemplate, n.Sandbox)
	if err != nil {
		return err
	}
	if in.SandboxTemplates[n.Sandbox], err = api.DecodeSpec[api.SandboxTemplateSpec](obj); err != nil {
		return fmt.Errorf("decode sandbox template %s: %w", n.Sandbox, err)
	}
	return nil
}

// skills freezes the bundle of every skill the agent profile lists. Each
// must be visible from the project (nearest scope, else shared with it),
// pushed to this server, approved, and not past its sunset (ADR 0025).
func (l *loader) skills(ctx context.Context, in *RunInputs, project, ref, agent string) error {
	prof, ok := in.AgentProfiles[agent]
	if !ok {
		return nil
	}
	for _, name := range prof.Skills {
		if _, done := in.Skills[name]; done {
			continue
		}
		fs, warn, err := l.skill(ctx, project, ref, name)
		if err != nil {
			return err
		}
		in.Skills[name] = fs
		if warn != "" {
			in.Warnings = append(in.Warnings, warn)
		}
	}
	return nil
}

func (l *loader) skill(ctx context.Context, project, ref, name string) (api.FrozenSkill, string, error) {
	bad := func(format string, a ...any) error {
		return &AdmissionError{Ref: ref, Reason: ReasonPolicyViolation, Problems: []Problem{{Message: fmt.Sprintf(format, a...)}}}
	}
	obj, err := l.findSkill(ctx, project, name)
	if err != nil {
		return api.FrozenSkill{}, "", err
	}
	if obj == nil {
		return api.FrozenSkill{}, "", &AdmissionError{Ref: ref, Reason: ReasonReferenceNotFound,
			Problems: []Problem{{Message: fmt.Sprintf("Skill %q is not visible from project %s", name, project)}}}
	}
	spec, err := api.DecodeSpec[api.SkillSpec](*obj)
	if err != nil {
		return api.FrozenSkill{}, "", fmt.Errorf("decode skill %s: %w", name, err)
	}
	at := obj.Metadata.Scope
	if spec.Digest == "" {
		return api.FrozenSkill{}, "", bad("skill %q (%s) has no bundle digest; push it with `bloomery skill push`", name, at)
	}
	if spec.Sunset != "" && l.now.UTC().Format(time.DateOnly) >= spec.Sunset {
		return api.FrozenSkill{}, "", bad("skill %q (%s) reached its sunset on %s", name, at, spec.Sunset)
	}
	b, err := l.q.GetSkillBundle(ctx, spec.Digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.FrozenSkill{}, "", bad("skill %q (%s): bundle %s was not pushed to this server; push it with `bloomery skill push`", name, at, spec.Digest)
	}
	if err != nil {
		return api.FrozenSkill{}, "", fmt.Errorf("load skill bundle: %w", err)
	}
	approved := b.RiskTier == 0 && strings.HasPrefix(at, "project/")
	if !approved {
		_, err := l.q.GetSkillApproval(ctx, db.GetSkillApprovalParams{Scope: at, Name: name, Digest: spec.Digest})
		if errors.Is(err, pgx.ErrNoRows) {
			return api.FrozenSkill{}, "", bad("skill %q (%s) is pending approval of bundle %s; an owner runs `bloomery skill approve %s --scope %s`",
				name, at, spec.Digest, name, at)
		}
		if err != nil {
			return api.FrozenSkill{}, "", fmt.Errorf("load skill approval: %w", err)
		}
	}
	warn := ""
	if spec.Deprecated != "" {
		warn = fmt.Sprintf("skill %q is deprecated: %s", name, spec.Deprecated)
	}
	fs := api.FrozenSkill{Digest: spec.Digest, RiskTier: int(b.RiskTier)}
	if spec.Source != nil {
		fs.Source = spec.Source.String()
	}
	return fs, warn, nil
}

// findSkill returns the nearest visible Skill named name, else the one
// (and only one) whose sharedWith names a scope the project sees.
func (l *loader) findSkill(ctx context.Context, project, name string) (*api.Object, error) {
	scope := api.Scope{Type: api.ScopeProject, Project: project}
	obj, err := l.findVisible(ctx, scope, api.KindSkill, name)
	if err != nil || obj != nil {
		return obj, err
	}
	visible, err := l.visibleScopes(ctx, scope)
	if err != nil {
		return nil, err
	}
	rows, err := l.q.FindLiveByKindNameAnyScope(ctx, db.FindLiveByKindNameAnyScopeParams{Kind: api.KindSkill, Name: name})
	if err != nil {
		return nil, fmt.Errorf("load skills named %s: %w", name, err)
	}
	var found []api.Object
	for _, r := range rows {
		o := toObject(r)
		spec, err := api.DecodeSpec[api.SkillSpec](o)
		if err != nil {
			return nil, fmt.Errorf("decode skill %s/%s: %w", r.Scope, name, err)
		}
		if slices.ContainsFunc(spec.SharedWith, func(s string) bool { return slices.Contains(visible, s) }) {
			found = append(found, o)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return &found[0], nil
	}
	scopes := make([]string, len(found))
	for i, o := range found {
		scopes[i] = o.Metadata.Scope
	}
	return nil, fmt.Errorf("skill %q is shared with project %s from several scopes %v; define it closer to the project", name, project, scopes)
}

// RunInputs reads, with q (the caller's transaction), everything needed to
// start project/workflow. A policy violation in the merged layers rejects the
// run rather than starting it with a clamped policy.
// RunInputs loads what a run of workflow in project from source freezes
// in its snapshot. Source selects the Policies' whenStartedBy layers
// (ADR 0041); empty adds none.
func (s *Service) RunInputs(ctx context.Context, q *db.Queries, project, workflow, source string) (RunInputs, error) {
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

	l := &loader{q: q, now: s.now()}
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

	wf, err := l.projectWorkflow(ctx, project, in.Project, workflow)
	if err != nil {
		return in, err
	}
	if wf == nil {
		return in, fmt.Errorf("workflow %s in project %s: %w", workflow, project, ErrNotFound)
	}
	if in.WorkflowRevID, err = wf.revision(ctx, q); err != nil {
		return in, err
	}
	in.Workflow, in.WorkflowGeneration, in.WorkflowSource = wf.Spec, wf.Generation, wf.Source
	if wf.Source != SourceProject {
		ref = fmt.Sprintf("Workflow %s (%s) in project %s", workflow, wf.Source, project)
		if roles := wf.unmappedRoles(in.Project); len(roles) > 0 {
			return in, reject(ref, ReasonInvalid, "spec.packs",
				"pack %s uses roles %v that are neither job roles of the project nor in its roleMapping", wf.pack, roles)
		}
	}

	base, err := l.projectLayers(ctx, project)
	if err != nil {
		return in, err
	}
	src, err := l.projectSourceLayers(ctx, project, source)
	if err != nil {
		return in, err
	}
	if in.Layers, err = workflowLayers(base, workflow, in.Workflow, src, ""); err != nil {
		return in, err
	}
	if in.Effective, err = s.mergeUnviolated(ref, in.Layers); err != nil {
		return in, err
	}
	// The layers are frozen with the run, so a node that violates them could
	// never run later either (ADR 0080).
	for _, layer := range nodePolicyLayers(in.Workflow) {
		if _, err := s.mergeUnviolated(ref, append(slices.Clip(in.Layers), layer)); err != nil {
			return in, err
		}
	}
	if err := l.referenced(ctx, project, ref, in.Workflow, &in); err != nil {
		return in, err
	}
	if err := l.fromPacks(ctx, project, in.Project, &in); err != nil {
		return in, err
	}
	projScope, err := api.ParseScope(proj.Scope)
	if err != nil {
		return in, err
	}
	if err := l.checkPools(ctx, ref, project, projScope, in.Project, in.Workflow); err != nil {
		return in, err
	}
	return in, nil
}

// mergeUnviolated merges layers, refusing ref when one loosens another.
func (s *Service) mergeUnviolated(ref string, layers []policy.Layer) (policy.Effective, error) {
	eff, err := s.policy.Merge(layers)
	if err != nil {
		return eff, fmt.Errorf("merge policy: %w", err)
	}
	if len(eff.Violations) > 0 {
		return eff, &AdmissionError{Ref: ref, Reason: ReasonPolicyViolation, Violations: eff.Violations}
	}
	return eff, nil
}

// fromPacks collects into in the artifact types of the project's packs,
// the first pack listed winning a name clash, their check rule digests and
// their holdout checks.
func (l *loader) fromPacks(ctx context.Context, project string, spec api.ProjectSpec, in *RunInputs) error {
	in.ArtifactTypes, in.CheckRules, in.Holdouts = map[string]api.ArtifactType{}, map[string]string{}, map[string]api.Holdout{}
	scope := api.Scope{Type: api.ScopeProject, Project: project}
	for _, use := range spec.Packs {
		pack, err := l.findVisible(ctx, scope, api.KindPack, use.Name)
		if err != nil {
			return fmt.Errorf("load pack %s: %w", use.Name, err)
		}
		if pack == nil {
			continue // reported by Project admission
		}
		pspec, err := api.DecodeSpec[api.PackSpec](*pack)
		if err != nil {
			return fmt.Errorf("decode pack %s: %w", use.Name, err)
		}
		for _, at := range pspec.ArtifactTypes {
			if _, ok := in.ArtifactTypes[at.Name]; !ok {
				in.ArtifactTypes[at.Name] = at
			}
		}
		if pspec.CheckRules != nil {
			in.CheckRules[use.Name] = pspec.CheckRules.Digest
		}
		if pspec.Holdout != nil {
			in.Holdouts[use.Name] = *pspec.Holdout
		}
	}
	return nil
}

// mcpServerApproved refuses an McpServer whose current spec has not been
// approved at its scope (ADR 0027).
func (l *loader) mcpServerApproved(ctx context.Context, ref, scope, name string, spec api.McpServerSpec) error {
	digest, err := spec.Digest()
	if err != nil {
		return err
	}
	_, err = l.q.GetMcpServerApproval(ctx, db.GetMcpServerApprovalParams{Scope: scope, Name: name, Digest: digest})
	if errors.Is(err, pgx.ErrNoRows) {
		return &AdmissionError{Ref: ref, Reason: ReasonPolicyViolation, Problems: []Problem{{Message: fmt.Sprintf(
			"MCP server %q (%s) is pending approval of spec %s; an owner runs `bloomery mcp approve %s --scope %s`",
			name, scope, digest, name, scope)}}}
	}
	if err != nil {
		return fmt.Errorf("load MCP server approval: %w", err)
	}
	return nil
}
