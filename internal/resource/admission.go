package resource

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/schedule"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// AdmissionHook is an optional extra check run last in the pipeline
// (DESIGN §6.2 step 5). Returning an error rejects the resource.
type AdmissionHook interface {
	Admit(ctx context.Context, obj api.Object) error
}

// admitter runs the semantic and policy steps of the admission pipeline for
// one pending resource, inside the apply transaction.
type admitter struct {
	// actor applies the resource.
	actor  string
	now    time.Time
	l      *loader
	policy *policy.Registry
	obj    api.Object
	scope  api.Scope
}

func (s *Service) admit(ctx context.Context, q *db.Queries, actor string, obj api.Object) error {
	scope, err := api.ParseScope(obj.Metadata.Scope)
	if err != nil {
		return reject(obj.Ref(), ReasonInvalid, "metadata.scope", "%v", err)
	}
	a := &admitter{actor: actor, now: s.now(), l: &loader{q: q, pending: &obj}, policy: s.policy, obj: obj, scope: scope}
	if err := a.checkScopeExists(ctx); err != nil {
		return err
	}
	if err := a.checkPrincipals(); err != nil {
		return err
	}
	switch obj.Kind {
	case api.KindOrganization:
		err = a.organization(ctx)
	case api.KindProject:
		err = a.project(ctx)
	case api.KindPolicy:
		err = a.policyResource(ctx)
	case api.KindPack:
		err = a.pack(ctx)
	case api.KindWorkflow:
		err = a.workflow(ctx)
	case api.KindMcpServer:
		err = a.mcpServer()
	case api.KindSkill:
		err = a.skill(ctx)
	case api.KindKnowledgeSource:
		err = a.knowledgeSource()
	case api.KindRunnerPool:
		err = a.runnerPool(ctx)
	}
	if err != nil {
		return err
	}
	for _, h := range s.hooks {
		if err := h.Admit(ctx, obj); err != nil {
			return reject(obj.Ref(), ReasonInvalid, "", "admission hook: %v", err)
		}
	}
	return nil
}

// checkScopeExists requires the resource the scope points at to be live.
func (a *admitter) checkScopeExists(ctx context.Context) error {
	ref := a.obj.Ref()
	switch a.scope.Type {
	case api.ScopeNone:
		return nil
	case api.ScopeOrg:
		_, err := a.l.q.GetLiveOrganization(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return reject(ref, ReasonReferenceNotFound, "metadata.scope", "no Organization exists; apply one first")
		}
		if err != nil {
			return fmt.Errorf("load organization: %w", err)
		}
	case api.ScopeUnit:
		path := a.scope.UnitPath
		parent := api.UnitScope(path[:len(path)-1]).String()
		unit, err := a.l.find(ctx, api.KindUnit, parent, path[len(path)-1])
		if err != nil {
			return err
		}
		if unit == nil {
			return reject(ref, ReasonReferenceNotFound, "metadata.scope", "unit %q does not exist", a.scope.String())
		}
	case api.ScopeProject:
		proj, err := a.l.project(ctx, a.scope.Project)
		if err != nil {
			return err
		}
		if proj == nil {
			return reject(ref, ReasonReferenceNotFound, "metadata.scope", "project %q does not exist", a.scope.Project)
		}
	}
	return nil
}

func (a *admitter) organization(ctx context.Context) error {
	row, err := a.l.q.GetLiveOrganization(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load organization: %w", err)
	}
	if row.Name != a.obj.Metadata.Name {
		return reject(a.obj.Ref(), ReasonConflict, "metadata.name",
			"organization %q already exists; an installation has exactly one", row.Name)
	}
	return nil
}

func (a *admitter) project(ctx context.Context) error {
	ref := a.obj.Ref()
	row, err := a.l.q.GetLiveProject(ctx, a.obj.Metadata.Name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load project: %w", err)
	}
	if err == nil && row.Scope != a.obj.Metadata.Scope {
		return reject(ref, ReasonConflict, "metadata.name",
			"project names are global and %q already exists in %s", row.Name, row.Scope)
	}
	spec, err := api.DecodeSpec[api.ProjectSpec](a.obj)
	if err != nil {
		return reject(ref, ReasonInvalid, "spec", "%v", err)
	}
	var problems []Problem
	var layers []string
	reason := ReasonInvalid
	for i, use := range spec.Packs {
		path := fmt.Sprintf("spec.packs[%d]", i)
		p, missing := a.checkPackUse(ctx, path, use, spec.JobRoles)
		problems = append(problems, p...)
		if missing {
			reason = ReasonReferenceNotFound
		}
		layers = append(layers, packLayer(use.Name))
	}
	problems = append(problems, checkSchedules(spec.Schedules)...)
	if len(spec.Schedules) > 0 {
		groups, err := groupsOf(ctx, a.l.q, a.actor, a.now)
		if err != nil {
			return err
		}
		roles := authz.ProjectRoles{Owners: spec.Owners, Members: spec.Members, JobRoles: spec.JobRoles}
		if !roles.IsMember(authz.Subject{ID: a.actor, Groups: groups}) {
			problems = append(problems, Problem{Path: "spec.schedules", Message: fmt.Sprintf(
				"scheduled runs start as the user who applies the project (ADR 0036), and %s is not a member of it: add them to owners or members", a.actor)})
		}
	}
	if len(problems) > 0 {
		return &AdmissionError{Ref: ref, Reason: reason, Problems: problems}
	}
	chain, err := a.l.projectLayers(ctx, a.obj.Metadata.Name)
	if err != nil {
		return err
	}
	return a.checkViolations(chain, append(layers, projectLayer(a.obj.Metadata.Name))...)
}

// checkPackUse validates one entry of a project's spec.packs; missing is
// true when the pack itself cannot be found.
func (a *admitter) checkPackUse(ctx context.Context, path string, use api.PackUse, jobRoles map[string][]string) (problems []Problem, missing bool) {
	pack, err := a.l.findVisible(ctx, a.scope, api.KindPack, use.Name)
	if err != nil {
		return []Problem{{Path: path, Message: err.Error()}}, false
	}
	if pack == nil {
		return []Problem{{Path: path + ".name", Message: fmt.Sprintf("pack %q is not visible from %s", use.Name, a.obj.Metadata.Scope)}}, true
	}
	pspec, err := api.DecodeSpec[api.PackSpec](*pack)
	if err != nil {
		return []Problem{{Path: path, Message: err.Error()}}, false
	}
	constraint, err := semver.NewConstraint(use.Version)
	if err != nil {
		problems = append(problems, Problem{Path: path + ".version", Message: fmt.Sprintf("invalid version constraint %q: %v", use.Version, err)})
	} else if v, err := semver.NewVersion(pspec.Version); err != nil || !constraint.Check(v) {
		problems = append(problems, Problem{Path: path + ".version",
			Message: fmt.Sprintf("pack %q is at version %s, which does not satisfy %q", use.Name, pspec.Version, use.Version)})
	}
	for _, packRole := range sortedMapKeys(use.RoleMapping) {
		projRole := use.RoleMapping[packRole]
		if !slices.Contains(pspec.Roles, packRole) {
			problems = append(problems, Problem{Path: path + ".roleMapping." + packRole, Message: fmt.Sprintf("pack %q has no role %q", use.Name, packRole)})
		}
		if _, ok := jobRoles[projRole]; !ok {
			problems = append(problems, Problem{Path: path + ".roleMapping." + packRole, Message: fmt.Sprintf("job role %q is not in spec.jobRoles", projRole)})
		}
	}
	return problems, false
}

func (a *admitter) policyResource(ctx context.Context) error {
	ref := a.obj.Ref()
	rows, err := a.l.q.ListLiveByKindScopes(ctx, db.ListLiveByKindScopesParams{Kind: api.KindPolicy, Scopes: []string{a.obj.Metadata.Scope}})
	if err != nil {
		return fmt.Errorf("load policies: %w", err)
	}
	for _, r := range rows {
		if r.Name != a.obj.Metadata.Name {
			return reject(ref, ReasonConflict, "metadata.scope",
				"scope %s already has policy %q; each layer has one Policy", a.obj.Metadata.Scope, r.Name)
		}
	}
	var chain []policy.Layer
	switch a.scope.Type {
	case api.ScopeProject:
		chain, err = a.l.projectLayers(ctx, a.scope.Project)
	default:
		chain, err = a.l.unitLayers(ctx, a.scope.UnitPath)
	}
	if err != nil {
		return err
	}
	if err := a.checkViolations(chain, scopeLayer(a.scope)); err != nil {
		return err
	}
	spec, err := api.DecodeSpec[api.PolicySpec](a.obj)
	if err != nil {
		return err
	}
	if err := a.sourcePolicies(ctx, chain, spec); err != nil {
		return err
	}
	return a.checkRequiredNotShadowed(ctx, spec.PolicyBody)
}

// sourcePolicies checks each whenStartedBy body (ADR 0041) against the
// chain above it: the scopes' layers, then their layers for that source
// down to this one.
func (a *admitter) sourcePolicies(ctx context.Context, chain []policy.Layer, spec api.PolicySpec) error {
	scopes := unitScopes(a.scope.UnitPath)
	if a.scope.Type == api.ScopeProject {
		scopes = append(scopes, policyScope{a.scope.String(), projectLayer(a.scope.Project)})
	}
	for _, source := range sortedMapKeys(spec.WhenStartedBy) {
		if !slices.Contains(api.RunSources, source) {
			return reject(a.obj.Ref(), ReasonInvalid, "spec.whenStartedBy."+source, "unknown run source; must be one of %v", api.RunSources)
		}
		src, err := a.l.sourceLayers(ctx, scopes, source)
		if err != nil {
			return err
		}
		if err := a.checkViolations(append(slices.Clip(chain), src...), sourceLayer(scopeLayer(a.scope), source)); err != nil {
			return err
		}
	}
	return nil
}

func (a *admitter) pack(ctx context.Context) error {
	spec, err := api.DecodeSpec[api.PackSpec](a.obj)
	if err != nil {
		return reject(a.obj.Ref(), ReasonInvalid, "spec", "%v", err)
	}
	if _, err := semver.NewVersion(spec.Version); err != nil {
		return reject(a.obj.Ref(), ReasonInvalid, "spec.version", "must be a semantic version: %v", err)
	}
	var problems []Problem
	for i, at := range spec.ArtifactTypes {
		if at.Schema != nil {
			problems = append(problems, schemaProblems(fmt.Sprintf("spec.artifactTypes[%d].schema.jsonSchema", i), at.Schema.JSONSchema)...)
		}
	}
	if len(problems) > 0 {
		return &AdmissionError{Ref: a.obj.Ref(), Reason: ReasonInvalid, Problems: problems}
	}
	if err := a.packWorkflows(spec); err != nil {
		return err
	}
	chain, err := a.l.unitLayers(ctx, a.scope.UnitPath)
	if err != nil {
		return err
	}
	name := packLayer(a.obj.Metadata.Name)
	if spec.Policy != nil {
		chain = append(chain, policy.Layer{Name: name, Body: *spec.Policy})
		if err := a.checkViolations(chain, name); err != nil {
			return err
		}
	}
	for _, w := range spec.Workflows {
		if err := a.workflowPolicy(chain, w.Name, w.Spec); err != nil {
			return err
		}
	}
	return nil
}

// packWorkflows checks a pack's workflows against the pack's roles (ADR
// 0031). References to agent profiles and the like resolve per project, at
// run start.
func (a *admitter) packWorkflows(spec api.PackSpec) error {
	var problems []Problem
	seen := map[string]bool{}
	for i, w := range spec.Workflows {
		path := fmt.Sprintf("spec.workflows[%d]", i)
		if seen[w.Name] {
			problems = append(problems, Problem{Path: path + ".name", Message: fmt.Sprintf("workflow %q is listed twice", w.Name)})
			continue
		}
		seen[w.Name] = true
		err := ValidateWorkflow(w.Spec, WorkflowContext{Roles: spec.Roles, Policy: a.policy})
		var pe *ProblemsError
		if errors.As(err, &pe) {
			for _, p := range pe.Problems {
				problems = append(problems, Problem{Path: path + "." + p.Path, Message: p.Message})
			}
		} else if err != nil {
			return err
		}
	}
	if len(problems) > 0 {
		return &AdmissionError{Ref: a.obj.Ref(), Reason: ReasonInvalid, Problems: problems}
	}
	return nil
}

// workflowPolicy rejects a workflow whose own or node policy layers loosen
// base, the chain above the workflow.
func (a *admitter) workflowPolicy(base []policy.Layer, name string, spec api.WorkflowSpec) error {
	chain, err := workflowLayers(base, name, spec, nil, "")
	if err != nil {
		return err
	}
	if err := a.checkViolations(chain, workflowLayer(name)); err != nil {
		return err
	}
	for _, layer := range nodePolicyLayers(spec) {
		if err := a.checkViolations(append(slices.Clip(chain), layer), layer.Name); err != nil {
			return err
		}
	}
	return nil
}

func (a *admitter) workflow(ctx context.Context) error {
	ref := a.obj.Ref()
	spec, err := api.DecodeSpec[api.WorkflowSpec](a.obj)
	if err != nil {
		return reject(ref, ReasonInvalid, "spec", "%v", err)
	}
	proj, err := a.l.project(ctx, a.scope.Project)
	if err != nil {
		return err
	}
	pspec, err := api.DecodeSpec[api.ProjectSpec](*proj)
	if err != nil {
		return err
	}
	if err := ValidateWorkflow(spec, WorkflowContext{Roles: sortedMapKeys(pspec.JobRoles), Policy: a.policy}); err != nil {
		var pe *ProblemsError
		if errors.As(err, &pe) {
			return &AdmissionError{Ref: ref, Reason: ReasonInvalid, Problems: pe.Problems}
		}
		return err
	}
	if problems := a.workflowRefs(ctx, spec); len(problems) > 0 {
		return &AdmissionError{Ref: ref, Reason: ReasonReferenceNotFound, Problems: problems}
	}
	base, err := a.l.projectLayers(ctx, a.scope.Project)
	if err != nil {
		return err
	}
	return a.workflowPolicy(base, a.obj.Metadata.Name, spec)
}

// workflowRefs checks that agent profiles, sandbox templates and data plans exist.
func (a *admitter) workflowRefs(ctx context.Context, spec api.WorkflowSpec) []Problem {
	var problems []Problem
	check := func(path, kind, name string) {
		if name == "" {
			return
		}
		obj, err := a.l.findVisible(ctx, a.scope, kind, name)
		if err != nil {
			problems = append(problems, Problem{Path: path, Message: err.Error()})
		} else if obj == nil {
			problems = append(problems, Problem{Path: path, Message: fmt.Sprintf("%s %q is not visible from %s", kind, name, a.scope.String())})
		}
	}
	for _, key := range sortedMapKeys(spec.Nodes) {
		n := spec.Nodes[key]
		path := "spec.nodes." + key
		nodes := []struct {
			path string
			n    api.Node
		}{{path, n}}
		if n.Template != nil {
			nodes = append(nodes, struct {
				path string
				n    api.Node
			}{path + ".template", *n.Template})
		}
		for _, x := range nodes {
			check(x.path+".agent", api.KindAgentProfile, x.n.Agent)
			if !x.n.SandboxOptional {
				check(x.path+".sandbox", api.KindSandboxTemplate, x.n.Sandbox)
			}
			if x.n.DataPlan != "" {
				obj, err := a.l.find(ctx, api.KindDataPlan, a.scope.String(), x.n.DataPlan)
				if err != nil || obj == nil {
					problems = append(problems, Problem{Path: x.path + ".dataPlan",
						Message: fmt.Sprintf("DataPlan %q does not exist in %s", x.n.DataPlan, a.scope.String())})
				}
			}
		}
	}
	return problems
}

// checkViolations merges chain and rejects violations raised by the given layers.
// Violations raised by other layers already existed and are left to explain.
func (a *admitter) checkViolations(chain []policy.Layer, layers ...string) error {
	eff, err := a.policy.Merge(chain)
	if err != nil {
		return reject(a.obj.Ref(), ReasonInvalid, "spec", "%v", err)
	}
	if v := eff.ViolationsBy(layers...); len(v) > 0 {
		return &AdmissionError{Ref: a.obj.Ref(), Reason: ReasonPolicyViolation, Violations: v}
	}
	return nil
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

var hexPin = regexp.MustCompile(`^[0-9a-f]{64}$`)

// mcpServer checks the transport's fields and the pins (ADR 0025).
func (a *admitter) mcpServer() error {
	ref := a.obj.Ref()
	if a.obj.Metadata.Name == api.ReservedKnowledgeMCPServer {
		return reject(ref, ReasonInvalid, "metadata.name", "%q is the runner's builtin knowledge server; use context.knowledgeSearch on a node", api.ReservedKnowledgeMCPServer)
	}
	spec, err := api.DecodeSpec[api.McpServerSpec](a.obj)
	if err != nil {
		return reject(ref, ReasonInvalid, "spec", "%v", err)
	}
	switch spec.Transport {
	case "http":
		u, err := url.Parse(spec.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return reject(ref, ReasonInvalid, "spec.url", "an http MCP server needs an http(s) URL")
		}
		if len(spec.Command) > 0 {
			return reject(ref, ReasonInvalid, "spec.command", "an http MCP server has no command")
		}
		if spec.Image != "" || len(spec.Env) > 0 || len(spec.Egress) > 0 {
			return reject(ref, ReasonInvalid, "spec.image", "image, env and egress are for stdio servers run as images")
		}
	case "stdio":
		if spec.URL != "" {
			return reject(ref, ReasonInvalid, "spec.url", "a stdio MCP server has no URL")
		}
		if spec.Image != "" {
			if err := checkMcpImage(ref, spec); err != nil {
				return err
			}
			break
		}
		if len(spec.Command) == 0 {
			return reject(ref, ReasonInvalid, "spec.command", "a stdio MCP server needs a command, or an image")
		}
		if len(spec.Env) > 0 || len(spec.Egress) > 0 {
			return reject(ref, ReasonInvalid, "spec.env", "env and egress are for stdio servers run as images; a command runs in the sandbox")
		}
		if len(spec.ToolPins) > 0 {
			return reject(ref, ReasonInvalid, "spec.toolPins", "tool pins are checked by the runner's gateway, which fronts http and image servers, not commands in the sandbox")
		}
	}
	for name, pin := range spec.ToolPins {
		if name == "" || !hexPin.MatchString(pin) {
			return reject(ref, ReasonInvalid, "spec.toolPins", "pin of tool %q must be 64 lowercase hex digits", name)
		}
	}
	return a.checkOwners(spec.Owners)
}

var (
	// mcpImageRe: a repository, an optional tag, and a required sha256
	// digest, so what runs is what was reviewed (ADR 0076).
	mcpImageRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*[a-z0-9](:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?@sha256:[a-f0-9]{64}$`)
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostPortRe  = regexp.MustCompile(`^[A-Za-z0-9.-]+:[0-9]{1,5}$`)
	mcpEnvLimit = 64
)

// checkMcpImage validates a stdio server run as an image.
func checkMcpImage(ref string, spec api.McpServerSpec) error {
	if !mcpImageRe.MatchString(spec.Image) {
		return reject(ref, ReasonInvalid, "spec.image", "image %q must be pinned by digest: <repo>[:tag]@sha256:<64 hex>", spec.Image)
	}
	if len(spec.Env) > mcpEnvLimit {
		return reject(ref, ReasonInvalid, "spec.env", "at most %d variables", mcpEnvLimit)
	}
	for k, v := range spec.Env {
		if !envNameRe.MatchString(k) || strings.ContainsAny(v, "\n\r\x00") {
			return reject(ref, ReasonInvalid, "spec.env", "variable %q: a name of letters, digits and _, and a one-line value", k)
		}
	}
	for _, e := range spec.Egress {
		if !hostPortRe.MatchString(e) {
			return reject(ref, ReasonInvalid, "spec.egress", "%q must be host:port", e)
		}
	}
	return nil
}

// checkSchedules validates a project's schedules (ADR 0036). The workflow
// and inputs are checked when a schedule fires: the workflow may be
// applied after the project.
func checkSchedules(schedules map[string]api.Schedule) []Problem {
	var problems []Problem
	for _, name := range sortedMapKeys(schedules) {
		sc, path := schedules[name], "spec.schedules."+name
		if !api.ValidName(name) {
			problems = append(problems, Problem{Path: path, Message: "schedule names are lowercase letters, digits and '-', at most 63 characters"})
		}
		if sc.Workflow == "" {
			problems = append(problems, Problem{Path: path + ".workflow", Message: "is required"})
		}
		loc, err := schedule.Location(sc.Timezone)
		if err != nil {
			problems = append(problems, Problem{Path: path + ".timezone", Message: err.Error()})
			continue
		}
		if _, err := schedule.ParseIn(sc.Cron, loc); err != nil {
			problems = append(problems, Problem{Path: path + ".cron", Message: err.Error()})
		}
	}
	return problems
}
