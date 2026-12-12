package engine

import (
	"fmt"
	"slices"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// ErrCodeRunnerPoolNotAllowed fails a node whose tasks would run in a pool
// the effective policy does not allow (ADR 0042).
const ErrCodeRunnerPoolNotAllowed = "runner_pool_not_allowed"

// placement is where a runner task may run (ADR 0042).
type placement struct {
	pool   string
	labels []string
}

// placement resolves a node's pool (the node's runsOn, else the project's,
// else default) and its required labels (the project's, the node's and
// policy runner.requiredLabels), and checks runner.allowedPools.
func (b *builder) placement(spec api.Node, pv policyView) (placement, *Error) {
	p := placement{pool: api.DefaultRunnerPool, labels: []string{}}
	for _, ro := range []*api.RunsOn{b.snap.RunsOn, spec.RunsOn} {
		if ro == nil {
			continue
		}
		if ro.Pool != "" {
			p.pool = ro.Pool
		}
		p.labels = append(p.labels, ro.Labels...)
	}
	if req, ok := pv.list("runner.requiredLabels"); ok {
		p.labels = append(p.labels, req...)
	}
	slices.Sort(p.labels)
	p.labels = slices.Compact(p.labels)
	if allowed, ok := pv.list("runner.allowedPools"); ok && !slices.Contains(allowed, p.pool) {
		return placement{}, &Error{Code: ErrCodeRunnerPoolNotAllowed, Message: fmt.Sprintf(
			"runner pool %q is not in policy runner.allowedPools %v; set runsOn.pool on the node or the project", p.pool, allowed)}
	}
	return p, nil
}

// section is the JobSpec's runner section, so the digest and the
// attestation cover where the task was meant to run.
func (p placement) section() map[string]any {
	labels := make([]any, len(p.labels))
	for i, l := range p.labels {
		labels[i] = l
	}
	return map[string]any{"pool": p.pool, "labels": labels}
}
