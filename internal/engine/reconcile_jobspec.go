package engine

import (
	"fmt"

	"github.com/duongbinh/bloomery/internal/expr"
	"github.com/duongbinh/bloomery/internal/policy"
	api "github.com/duongbinh/bloomery/pkg/resource"
)

// jobSpec builds the task payload for an agent, script or action node. The
// effective policy is computed here with the Node layer added (DESIGN §10.3).
// The full runner JobSpec (repo, credentials, sandbox details) is M3; this
// carries what the engine knows.
func (b *builder) jobSpec(n Node, spec api.Node, attempt int) (map[string]any, *Error) {
	layers := append([]policy.Layer(nil), b.snap.PolicyLayers...)
	if spec.Policy != nil {
		layers = append(layers, policy.Layer{Name: "node/" + n.Key, Body: *spec.Policy})
	}
	eff, err := b.r.policy.Merge(layers)
	if err != nil {
		return nil, &Error{Code: ErrCodeNodeFailed, Message: fmt.Sprintf("policy: %v", err)}
	}
	if len(eff.Violations) > 0 { // DESIGN §10.3: hit at runtime → blocked(policy); v0.1 fails the node
		return nil, &Error{Code: ErrCodeNodeFailed, Message: "policy violation: " + eff.Violations[0].String()}
	}
	job := map[string]any{
		"runId":   b.st.Run.ID,
		"nodeKey": n.Key,
		"visit":   int64(n.Visit),
		"attempt": int64(attempt),
		"kind":    taskKind(spec.Type),
		"policy":  eff.Values,
	}
	vars := b.vars(n)
	switch spec.Type {
	case api.NodeAgent:
		prompt, e := b.render(spec.Prompt, vars)
		if e != nil {
			return nil, e
		}
		job["agent"] = map[string]any{"profile": spec.Agent, "prompt": prompt}
		job["produces"] = toAny(spec.Produces)
		job["verify"] = spec.Verify
		job["sandbox"] = map[string]any{"template": spec.Sandbox}
		job["dataPlan"] = spec.DataPlan
	case api.NodeScript:
		run, e := b.render(spec.Run, vars)
		if e != nil {
			return nil, e
		}
		job["script"] = map[string]any{"run": run}
		job["produces"] = toAny(spec.Produces)
		job["sandbox"] = map[string]any{"template": spec.Sandbox}
		job["dataPlan"] = spec.DataPlan
	case api.NodeAction:
		with, e := b.renderValue(spec.With, vars)
		if e != nil {
			return nil, e
		}
		withMap, _ := with.(map[string]any)
		job["action"] = map[string]any{"name": spec.Action, "with": orEmpty(withMap)}
	}
	return job, nil
}

func (b *builder) render(tmpl string, vars expr.Vars) (string, *Error) {
	t, err := b.r.nodeEnv.ParseTemplate(tmpl)
	if err != nil {
		return "", &Error{Code: ErrCodeExpression, Message: err.Error()}
	}
	out, err := t.Render(vars)
	if err != nil {
		return "", &Error{Code: ErrCodeExpression, Message: err.Error()}
	}
	return out, nil
}

// renderValue renders templates in every string of an action's arguments.
func (b *builder) renderValue(v any, vars expr.Vars) (any, *Error) {
	switch t := v.(type) {
	case string:
		return b.render(t, vars)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			r, e := b.renderValue(x, vars)
			if e != nil {
				return nil, e
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			r, e := b.renderValue(x, vars)
			if e != nil {
				return nil, e
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}
