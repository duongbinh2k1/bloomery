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
func (l *loader) policyAt(ctx context.Context, scope string) (*api.PolicyBody, error) {
	if p := l.pending; p != nil && p.Kind == api.KindPolicy && p.Metadata.Scope == scope {
		spec, err := api.DecodeSpec[api.PolicySpec](*p)
		if err != nil {
			return nil, err
		}
		return &spec.PolicyBody, nil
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
	return &spec.PolicyBody, nil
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

// unitLayers returns the org layer and one layer per unit down path.
func (l *loader) unitLayers(ctx context.Context, path []string) ([]policy.Layer, error) {
	var layers []policy.Layer
	add := func(scope, name string) error {
		body, err := l.policyAt(ctx, scope)
		if err != nil || body == nil {
			return err
		}
		layers = append(layers, policy.Layer{Name: name, Body: *body})
		return nil
	}
	if err := add("org", orgLayer()); err != nil {
		return nil, err
	}
	for i := 1; i <= len(path); i++ {
		if err := add(api.UnitScope(path[:i]).String(), unitLayer(path[:i])); err != nil {
			return nil, err
		}
	}
	return layers, nil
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
		layers = append(layers, policy.Layer{Name: projectLayer(name), Body: *body})
	}
	return layers, nil
}

// workflowLayers extends projectLayers with the workflow and, if node is not
// empty, that node's layer.
func workflowLayers(base []policy.Layer, wfName string, spec api.WorkflowSpec, node string) ([]policy.Layer, error) {
	layers := append([]policy.Layer(nil), base...)
	if spec.Policy != nil {
		layers = append(layers, policy.Layer{Name: workflowLayer(wfName), Body: *spec.Policy})
	}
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
