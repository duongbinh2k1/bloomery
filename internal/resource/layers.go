package resource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// loader reads resources for admission and explain. pending, when set, is
// the resource being applied: it replaces the stored version so the checks
// see the state after the apply.
type loader struct {
	q       *db.Queries
	pending *api.Object
	// now is the clock for skill sunsets at run start.
	now time.Time
}

// Layer names used in explain output and errors (DESIGN §10.1).
func orgLayer() string                 { return "org" }
func unitLayer(path []string) string   { return "unit/" + strings.Join(path, "/") }
func packLayer(name string) string     { return "pack/" + name }
func projectLayer(name string) string  { return "project/" + name }
func workflowLayer(name string) string { return "workflow/" + name }
func nodeLayer(key string) string      { return "node/" + key }

// sourceLayer names the layer a scope's Policy adds for runs from source.
func sourceLayer(scopeLayer, source string) string { return scopeLayer + "/startedBy:" + source }

func scopeLayer(s api.Scope) string {
	switch s.Type {
	case api.ScopeUnit:
		return unitLayer(s.UnitPath)
	case api.ScopeProject:
		return projectLayer(s.Project)
	default:
		return orgLayer()
	}
}

// find returns the live resource kind/scope/name, honouring pending.
func (l *loader) find(ctx context.Context, kind, scope, name string) (*api.Object, error) {
	if p := l.pending; p != nil && p.Kind == kind && p.Metadata.Scope == scope && p.Metadata.Name == name {
		return p, nil
	}
	row, err := l.q.GetResource(ctx, db.GetResourceParams{Kind: kind, Scope: scope, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load %s %s/%s: %w", kind, scope, name, err)
	}
	obj := toObject(row)
	return &obj, nil
}

// policyAt returns the Policy placed at scope, if any (at most one per scope).
func (l *loader) policyAt(ctx context.Context, scope string) (*api.PolicySpec, error) {
	if p := l.pending; p != nil && p.Kind == api.KindPolicy && p.Metadata.Scope == scope {
		spec, err := api.DecodeSpec[api.PolicySpec](*p)
		if err != nil {
			return nil, err
		}
		return &spec, nil
	}
	rows, err := l.q.ListLiveByKindScopes(ctx, db.ListLiveByKindScopesParams{Kind: api.KindPolicy, Scopes: []string{scope}})
	if err != nil {
		return nil, fmt.Errorf("load policy at %s: %w", scope, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	spec, err := api.DecodeSpec[api.PolicySpec](toObject(rows[0]))
	if err != nil {
		return nil, err
	}
	return &spec, nil
}

// project returns the live project named name, honouring pending.
func (l *loader) project(ctx context.Context, name string) (*api.Object, error) {
	if p := l.pending; p != nil && p.Kind == api.KindProject && p.Metadata.Name == name {
		return p, nil
	}
	row, err := l.q.GetLiveProject(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load project %s: %w", name, err)
	}
	obj := toObject(row)
	return &obj, nil
}

// visibleScopes lists the scopes visible from s, nearest first:
// project/<p>, unit/<a/b>, unit/<a>, org.
func (l *loader) visibleScopes(ctx context.Context, s api.Scope) ([]string, error) {
	var out []string
	unitPath := s.UnitPath
	if s.Type == api.ScopeProject {
		out = append(out, s.String())
		proj, err := l.project(ctx, s.Project)
		if err != nil {
			return nil, err
		}
		if proj == nil {
			return nil, fmt.Errorf("project %q does not exist", s.Project)
		}
		ps, err := api.ParseScope(proj.Metadata.Scope)
		if err != nil {
			return nil, err
		}
		unitPath = ps.UnitPath
	}
	for i := len(unitPath); i > 0; i-- {
		out = append(out, api.UnitScope(unitPath[:i]).String())
	}
	return append(out, "org"), nil
}

// findVisible returns the nearest live resource of kind named name visible from s.
func (l *loader) findVisible(ctx context.Context, s api.Scope, kind, name string) (*api.Object, error) {
	scopes, err := l.visibleScopes(ctx, s)
	if err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		obj, err := l.find(ctx, kind, sc, name)
		if err != nil || obj != nil {
			return obj, err
		}
	}
	return nil, nil
}

// policyScope is a scope that may hold a Policy, with its layer's name.
type policyScope struct{ scope, layer string }

// unitScopes lists the org and each unit down path, top first.
func unitScopes(path []string) []policyScope {
	out := []policyScope{{"org", orgLayer()}}
	for i := 1; i <= len(path); i++ {
		out = append(out, policyScope{api.UnitScope(path[:i]).String(), unitLayer(path[:i])})
	}
	return out
}

// unitLayers returns the org layer and one layer per unit down path.
func (l *loader) unitLayers(ctx context.Context, path []string) ([]policy.Layer, error) {
	var layers []policy.Layer
	for _, ps := range unitScopes(path) {
		spec, err := l.policyAt(ctx, ps.scope)
		if err != nil {
			return nil, err
		}
		if spec != nil {
			layers = append(layers, policy.Layer{Name: ps.layer, Body: spec.PolicyBody})
		}
	}
	return layers, nil
}

// sourceLayers returns the layers the Policies at scopes add for runs from
// source (ADR 0041), in the order of scopes.
func (l *loader) sourceLayers(ctx context.Context, scopes []policyScope, source string) ([]policy.Layer, error) {
	var layers []policy.Layer
	for _, ps := range scopes {
		spec, err := l.policyAt(ctx, ps.scope)
		if err != nil {
			return nil, err
		}
		if spec == nil {
			continue
		}
		if body, ok := spec.WhenStartedBy[source]; ok {
			layers = append(layers, policy.Layer{Name: sourceLayer(ps.layer, source), Body: body})
		}
	}
	return layers, nil
}

// projectSourceLayers returns the layers for runs of project from source:
// the org's, then each unit's down to the project, then the project's.
func (l *loader) projectSourceLayers(ctx context.Context, project, source string) ([]policy.Layer, error) {
	if source == "" {
		return nil, nil
	}
	proj, err := l.project(ctx, project)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, fmt.Errorf("project %q does not exist", project)
	}
	ps, err := api.ParseScope(proj.Metadata.Scope)
	if err != nil {
		return nil, err
	}
	scopes := append(unitScopes(ps.UnitPath), policyScope{api.Scope{Type: api.ScopeProject, Project: project}.String(), projectLayer(project)})
	return l.sourceLayers(ctx, scopes, source)
}

// projectLayers returns org → units → packs (in spec.packs order) → project.
func (l *loader) projectLayers(ctx context.Context, name string) ([]policy.Layer, error) {
	proj, err := l.project(ctx, name)
	if err != nil {
		return nil, err
	}
	if proj == nil {
		return nil, fmt.Errorf("project %q does not exist", name)
	}
	ps, err := api.ParseScope(proj.Metadata.Scope)
	if err != nil {
		return nil, err
	}
	layers, err := l.unitLayers(ctx, ps.UnitPath)
	if err != nil {
		return nil, err
	}
	spec, err := api.DecodeSpec[api.ProjectSpec](*proj)
	if err != nil {
		return nil, err
	}
	for _, use := range spec.Packs {
		pack, err := l.findVisible(ctx, ps, api.KindPack, use.Name)
		if err != nil {
			return nil, err
		}
		if pack == nil {
			continue // reported by Project admission
		}
		pspec, err := api.DecodeSpec[api.PackSpec](*pack)
		if err != nil {
			return nil, err
		}
		if pspec.Policy != nil {
			layers = append(layers, policy.Layer{Name: packLayer(use.Name), Body: *pspec.Policy})
		}
	}
	body, err := l.policyAt(ctx, api.Scope{Type: api.ScopeProject, Project: name}.String())
	if err != nil {
		return nil, err
	}
	if body != nil {
		layers = append(layers, policy.Layer{Name: projectLayer(name), Body: body.PolicyBody})
	}
	return layers, nil
}

// workflowLayers extends projectLayers with the workflow, then the layers
// for the run's source and, if node is not empty, that node's layer.
func workflowLayers(base []policy.Layer, wfName string, spec api.WorkflowSpec, source []policy.Layer, node string) ([]policy.Layer, error) {
	layers := append([]policy.Layer(nil), base...)
	if spec.Policy != nil {
		layers = append(layers, policy.Layer{Name: workflowLayer(wfName), Body: *spec.Policy})
	}
	layers = append(layers, source...)
	if node == "" {
		return layers, nil
	}
	n, ok := spec.Nodes[node]
	if !ok {
		return nil, fmt.Errorf("workflow %q has no node %q", wfName, node)
	}
	if n.Policy != nil {
		layers = append(layers, policy.Layer{Name: nodeLayer(node), Body: *n.Policy})
	}
	return layers, nil
}

// nodePolicyLayers returns the layers the nodes of a workflow add when
// their tasks are created (DESIGN §10.3), by node key: a node's own and a
// foreach template's, both named after the node. Each applies on its own.
func nodePolicyLayers(spec api.WorkflowSpec) []policy.Layer {
	var layers []policy.Layer
	for _, key := range sortedMapKeys(spec.Nodes) {
		n := spec.Nodes[key]
		if n.Policy != nil {
			layers = append(layers, policy.Layer{Name: nodeLayer(key), Body: *n.Policy})
		}
		if n.Template != nil && n.Template.Policy != nil {
			layers = append(layers, policy.Layer{Name: nodeLayer(key), Body: *n.Template.Policy})
		}
	}
	return layers
}
