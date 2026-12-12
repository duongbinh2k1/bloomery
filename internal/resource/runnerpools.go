package resource

import (
	"context"
	"fmt"
	"slices"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// findRunnerPool returns the live RunnerPool named name, nil if none.
// Names are unique in the organization (ADR 0042).
func findRunnerPool(ctx context.Context, q *db.Queries, name string) (*api.Object, error) {
	rows, err := q.FindLiveByKindNameAnyScope(ctx, db.FindLiveByKindNameAnyScopeParams{Kind: api.KindRunnerPool, Name: name})
	if err != nil {
		return nil, fmt.Errorf("load runner pool %s: %w", name, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	obj := toObject(rows[0])
	return &obj, nil
}

// CheckRunnerPool refuses a pool runners cannot join: one that is neither
// default nor a RunnerPool (ADR 0042).
func CheckRunnerPool(ctx context.Context, q *db.Queries, name string) error {
	if name == api.DefaultRunnerPool {
		return nil
	}
	pool, err := findRunnerPool(ctx, q, name)
	if err != nil {
		return err
	}
	if pool == nil {
		return reject("RunnerPool "+name, ReasonReferenceNotFound, "pool", "no RunnerPool %q; apply one first", name)
	}
	return nil
}

// runsOnPools lists the pools the workflow's runner tasks would use,
// sorted: each agent, script and foreach node's own pool (a foreach's
// for its integrate task, its template's for its items), else the
// project's, else default (ADR 0042).
func runsOnPools(ps api.ProjectSpec, wf api.WorkflowSpec) []string {
	base := api.DefaultRunnerPool
	if ps.RunsOn != nil && ps.RunsOn.Pool != "" {
		base = ps.RunsOn.Pool
	}
	var out []string
	add := func(n *api.Node) {
		if n == nil || (n.Type != api.NodeAgent && n.Type != api.NodeScript && n.Type != api.NodeForeach) {
			return
		}
		pool := base
		if n.RunsOn != nil && n.RunsOn.Pool != "" {
			pool = n.RunsOn.Pool
		}
		if !slices.Contains(out, pool) {
			out = append(out, pool)
		}
	}
	for _, n := range wf.Nodes {
		add(&n)
		add(n.Template)
	}
	slices.Sort(out)
	return out
}

// checkPools refuses a run of project (at projectScope) whose project or
// workflow names a pool that does not exist or does not let the project
// use it: the pool must be at org or a unit above the project, and list
// the project in allowedProjects when that is set.
func (l *loader) checkPools(ctx context.Context, ref, project string, projectScope api.Scope, ps api.ProjectSpec, wf api.WorkflowSpec) error {
	for _, name := range runsOnPools(ps, wf) {
		obj, err := findRunnerPool(ctx, l.q, name)
		if err != nil {
			return err
		}
		if obj == nil {
			if name == api.DefaultRunnerPool {
				continue
			}
			return reject(ref, ReasonReferenceNotFound, "runsOn.pool", "no RunnerPool %q", name)
		}
		if err := poolAllows(ref, project, projectScope, *obj); err != nil {
			return err
		}
	}
	return nil
}

// poolAllows checks that pool lets project use it.
func poolAllows(ref, project string, projectScope api.Scope, pool api.Object) error {
	ps, err := api.ParseScope(pool.Metadata.Scope)
	if err != nil {
		return err
	}
	if ps.Type == api.ScopeUnit && (len(ps.UnitPath) > len(projectScope.UnitPath) || !slices.Equal(ps.UnitPath, projectScope.UnitPath[:len(ps.UnitPath)])) {
		return reject(ref, ReasonForbidden, "runsOn.pool", "RunnerPool %s is at %s, which is not above project %s", pool.Metadata.Name, pool.Metadata.Scope, project)
	}
	spec, err := api.DecodeSpec[api.RunnerPoolSpec](pool)
	if err != nil {
		return err
	}
	if len(spec.AllowedProjects) > 0 && !slices.Contains(spec.AllowedProjects, project) {
		return reject(ref, ReasonForbidden, "runsOn.pool", "RunnerPool %s does not list project %s in allowedProjects", pool.Metadata.Name, project)
	}
	return nil
}

// runnerPool checks that a RunnerPool's name is unique in the
// organization: runners and runsOn name pools without a scope.
func (a *admitter) runnerPool(ctx context.Context) error {
	if _, err := api.DecodeSpec[api.RunnerPoolSpec](a.obj); err != nil {
		return reject(a.obj.Ref(), ReasonInvalid, "spec", "%v", err)
	}
	rows, err := a.l.q.FindLiveByKindNameAnyScope(ctx, db.FindLiveByKindNameAnyScopeParams{Kind: api.KindRunnerPool, Name: a.obj.Metadata.Name})
	if err != nil {
		return fmt.Errorf("load runner pools: %w", err)
	}
	for _, r := range rows {
		if r.Scope != a.obj.Metadata.Scope {
			return reject(a.obj.Ref(), ReasonConflict, "metadata.name", "RunnerPool %q already exists at %s; pool names are unique in the organization", a.obj.Metadata.Name, r.Scope)
		}
	}
	return nil
}
