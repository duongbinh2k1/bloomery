package policy

import (
	"fmt"
	"slices"
	"sort"

	"github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Layer is one level of the policy chain, top to bottom:
// Organization → Unit… → Pack → Project → Workflow → Node (DESIGN §10.1).
type Layer struct {
	// Name identifies the layer in explain output and errors, e.g. "unit/dev-center".
	Name string
	Body resource.PolicyBody
}

// Effective is the merged policy of a chain of layers.
type Effective struct {
	// Values are the effective values after defaults and clamping.
	Values map[string]any `json:"values"`
	// Mandatory are the combined mandatory constraints.
	Mandatory map[string]any `json:"mandatory"`
	// Explain says where each value and constraint comes from.
	Explain map[string]FieldExplain `json:"explain"`
	// Violations lists lower layers that tried to loosen a mandatory field.
	Violations []Violation `json:"violations"`
}

// FieldExplain is the provenance of one field.
type FieldExplain struct {
	Value          any    `json:"value"`
	ValueLayer     string `json:"valueLayer"`
	Mandatory      any    `json:"mandatory,omitempty"`
	MandatoryLayer string `json:"mandatoryLayer,omitempty"`
	// Clamped is true when a default was tightened to fit Mandatory.
	Clamped bool `json:"clamped,omitempty"`
}

// Violation records a layer that tried to loosen a mandatory constraint set above it.
type Violation struct {
	Field      string `json:"field"`
	Layer      string `json:"layer"`
	Value      any    `json:"value"`
	Limit      any    `json:"limit"`
	LimitLayer string `json:"limitLayer"`
	Op         string `json:"op"`
}

func (v Violation) String() string {
	return fmt.Sprintf("%s: %s sets %s, looser than %s set by %s (%s)",
		v.Field, v.Layer, formatValue(v.Value), formatValue(v.Limit), v.LimitLayer, v.Op)
}

// Merge computes the effective policy of layers (DESIGN §10.3). It returns an
// error only for invalid fields or values; loosening is reported in Violations.
func (r *Registry) Merge(layers []Layer) (Effective, error) {
	type flatLayer struct {
		name                string
		mandatory, defaults map[string]any
	}
	flat := make([]flatLayer, 0, len(layers))
	for _, l := range layers {
		m, err := r.Flatten(l.Body.Mandatory)
		if err != nil {
			return Effective{}, fmt.Errorf("%s: mandatory: %w", l.Name, err)
		}
		d, err := r.Flatten(l.Body.Defaults)
		if err != nil {
			return Effective{}, fmt.Errorf("%s: defaults: %w", l.Name, err)
		}
		flat = append(flat, flatLayer{name: l.Name, mandatory: m, defaults: d})
	}

	eff := Effective{
		Values:     map[string]any{},
		Mandatory:  map[string]any{},
		Explain:    map[string]FieldExplain{},
		Violations: []Violation{},
	}
	mandatoryLayer := map[string]string{}

	// 1. Combine mandatory sections top to bottom, recording loosening.
	for _, l := range flat {
		for _, path := range sortedKeys(l.mandatory) {
			f := r.fields[path]
			next := l.mandatory[path]
			cur, exists := eff.Mandatory[path]
			if !exists {
				eff.Mandatory[path] = next
				mandatoryLayer[path] = l.name
				continue
			}
			if looser(f, cur, next) {
				eff.Violations = append(eff.Violations, Violation{
					Field: path, Layer: l.name, Value: next,
					Limit: cur, LimitLayer: mandatoryLayer[path], Op: f.Op.String(),
				})
			}
			combined := combine(f, cur, next)
			if !equal(combined, cur) {
				eff.Mandatory[path] = combined
				mandatoryLayer[path] = l.name
			}
		}
	}

	// 2. Apply defaults top to bottom; the lowest layer that sets a field wins.
	valueLayer := map[string]string{}
	for _, l := range flat {
		for path, v := range l.defaults {
			eff.Values[path] = v
			valueLayer[path] = l.name
		}
	}

	// 3. Clamp values to mandatory; a mandatory field without a default takes the mandatory value.
	for path, m := range eff.Mandatory {
		v, ok := eff.Values[path]
		if !ok {
			eff.Values[path] = m
			valueLayer[path] = mandatoryLayer[path]
			continue
		}
		clamped := clamp(r.fields[path], v, m)
		if !equal(clamped, v) {
			eff.Values[path] = clamped
			eff.Explain[path] = FieldExplain{Clamped: true}
		}
	}

	for path, v := range eff.Values {
		e := eff.Explain[path]
		e.Value = v
		e.ValueLayer = valueLayer[path]
		if m, ok := eff.Mandatory[path]; ok {
			e.Mandatory = m
			e.MandatoryLayer = mandatoryLayer[path]
		}
		eff.Explain[path] = e
	}
	sort.SliceStable(eff.Violations, func(i, j int) bool { return eff.Violations[i].Field < eff.Violations[j].Field })
	return eff, nil
}

// ViolationsBy returns the violations raised by the named layers.
func (e Effective) ViolationsBy(layers ...string) []Violation {
	var out []Violation
	for _, v := range e.Violations {
		if slices.Contains(layers, v.Layer) {
			out = append(out, v)
		}
	}
	return out
}

// looser reports whether next relaxes cur under f's operator.
func looser(f Field, cur, next any) bool {
	switch f.Op {
	case Ceiling:
		return num(next) > num(cur)
	case Floor:
		return num(next) < num(cur)
	case Subset:
		return !isSubset(next.([]string), cur.([]string))
	case Superset:
		return false
	case StickyTrue:
		return cur.(bool) && !next.(bool)
	case Ordered:
		return rank(f, next) < rank(f, cur)
	default:
		return false
	}
}

// combine returns the stricter of two mandatory values.
func combine(f Field, cur, next any) any {
	switch f.Op {
	case Ceiling:
		if num(next) < num(cur) {
			return next
		}
		return cur
	case Floor:
		if num(next) > num(cur) {
			return next
		}
		return cur
	case Subset:
		return intersect(cur.([]string), next.([]string))
	case Superset:
		return union(cur.([]string), next.([]string))
	case StickyTrue:
		return cur.(bool) || next.(bool)
	case Ordered:
		if rank(f, next) > rank(f, cur) {
			return next
		}
		return cur
	default:
		return cur
	}
}

// clamp tightens a value to fit the mandatory constraint m.
func clamp(f Field, v, m any) any {
	switch f.Op {
	case Subset:
		return intersect(v.([]string), m.([]string))
	case StickyTrue:
		if m.(bool) {
			return true
		}
		return v
	default: // the stricter of value and constraint, same rule as combine
		return combine(f, v, m)
	}
}

func num(v any) float64 {
	switch n := v.(type) {
	case int64:
		return float64(n)
	case float64:
		return n
	default:
		panic(fmt.Sprintf("policy: not a number: %T", v)) // values are normalized by Flatten
	}
}

func rank(f Field, v any) int { return slices.Index(f.Levels, v.(string)) }

func isSubset(sub, of []string) bool {
	for _, s := range sub {
		if !slices.Contains(of, s) {
			return false
		}
	}
	return true
}

func intersect(a, b []string) []string {
	out := []string{}
	for _, s := range a {
		if slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

func union(a, b []string) []string {
	return uniqueSorted(append(slices.Clone(a), b...))
}

func equal(a, b any) bool {
	as, aok := a.([]string)
	bs, bok := b.([]string)
	if aok || bok {
		return aok && bok && slices.Equal(as, bs)
	}
	return a == b
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func formatValue(v any) string {
	switch t := v.(type) {
	case []string:
		return fmt.Sprintf("%q", t)
	case float64:
		return fmt.Sprintf("%g", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}
