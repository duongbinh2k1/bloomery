// Package policy implements the policy field registry, merge, clamp and
// explain (DESIGN §10).
package policy

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// Op is a field's merge operator (DESIGN §10.2).
type Op int

// Merge operators.
const (
	// Ceiling: numbers, the minimum wins; a lower layer may not raise it.
	Ceiling Op = iota
	// Floor: numbers, the maximum wins; a lower layer may not lower it.
	Floor
	// Subset: lists, the intersection wins; a lower layer must list a subset.
	Subset
	// Superset: lists, the union wins; a lower layer can only add, so it never violates.
	Superset
	// StickyTrue: bools, once true a lower layer may not set false.
	StickyTrue
	// Ordered: an ordered enum, the highest level wins; a lower layer may not go lower.
	Ordered
)

func (o Op) String() string {
	return [...]string{"ceiling", "floor", "subset", "superset", "stickyTrue", "ordered"}[o]
}

// Type is a field's value type.
type Type int

// Value types. Normalized values are int64, float64, []string (sorted, unique),
// bool or string (an Ordered enum level).
const (
	TypeInt Type = iota
	TypeNumber
	TypeStringList
	TypeBool
	TypeEnum
)

// Field is one registered policy field.
type Field struct {
	Path string
	Op   Op
	Type Type
	// Levels lists an Ordered enum from lowest to highest.
	Levels []string
}

// Registry maps dotted field paths to their definitions.
type Registry struct {
	fields map[string]Field
}

// NewRegistry validates and registers fields.
func NewRegistry(fields ...Field) (*Registry, error) {
	r := &Registry{fields: make(map[string]Field, len(fields))}
	for _, f := range fields {
		if err := r.add(f); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Registry) add(f Field) error {
	if f.Path == "" || strings.HasPrefix(f.Path, ".") || strings.HasSuffix(f.Path, ".") {
		return fmt.Errorf("register policy field %q: invalid path", f.Path)
	}
	if _, dup := r.fields[f.Path]; dup {
		return fmt.Errorf("register policy field %q: already registered", f.Path)
	}
	for p := range r.fields {
		if strings.HasPrefix(p, f.Path+".") || strings.HasPrefix(f.Path, p+".") {
			return fmt.Errorf("register policy field %q: overlaps %q", f.Path, p)
		}
	}
	want := map[Op][]Type{
		Ceiling: {TypeInt, TypeNumber}, Floor: {TypeInt, TypeNumber},
		Subset: {TypeStringList}, Superset: {TypeStringList},
		StickyTrue: {TypeBool}, Ordered: {TypeEnum},
	}[f.Op]
	if !slices.Contains(want, f.Type) {
		return fmt.Errorf("register policy field %q: operator %s does not apply to its type", f.Path, f.Op)
	}
	if f.Op == Ordered && len(f.Levels) < 2 {
		return fmt.Errorf("register policy field %q: ordered field needs at least two levels", f.Path)
	}
	r.fields[f.Path] = f
	return nil
}

// Field returns the field registered at path.
func (r *Registry) Field(path string) (Field, bool) {
	f, ok := r.fields[path]
	return f, ok
}

// Paths returns every registered path, sorted.
func (r *Registry) Paths() []string {
	out := make([]string, 0, len(r.fields))
	for p := range r.fields {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// isPrefix reports whether path is a proper prefix of some field (a nesting level).
func (r *Registry) isPrefix(path string) bool {
	for p := range r.fields {
		if strings.HasPrefix(p, path+".") {
			return true
		}
	}
	return false
}

// Classification levels for knowledge.maxClassification, loosest to
// strictest: a ceiling of "public" is stricter than one of "restricted".
var classificationLevels = []string{"restricted", "confidential", "internal", "public"}

// What touching a protected path does, loosest to strictest (ADR 0040).
var protectedChangeLevels = []string{"review", "fail"}

// What a secret already in the repository does to an agent task, loosest
// to strictest (ADR 0054). Unset means warn.
var baseSecretLevels = []string{"off", "warn", "fail"}

// Isolation levels for sandbox.minIsolation, lowest to highest (DESIGN §13.2).
var isolationLevels = []string{"process", "container", "microvm"}

// DefaultFields are the v0.1 policy fields (DESIGN §10.4).
func DefaultFields() []Field {
	return []Field{
		{Path: "agent.allowedHarnesses", Op: Subset, Type: TypeStringList},
		{Path: "agent.allowedTools", Op: Subset, Type: TypeStringList},
		{Path: "agent.maxTurns", Op: Ceiling, Type: TypeInt},
		{Path: "models.allowed", Op: Subset, Type: TypeStringList},
		{Path: "task.timeoutMinutes", Op: Ceiling, Type: TypeInt},
		{Path: "verify.required", Op: StickyTrue, Type: TypeBool},
		{Path: "verify.maxFixRounds", Op: Ceiling, Type: TypeInt},
		{Path: "verify.requiredChecks", Op: Superset, Type: TypeStringList},
		// Checks on a foreach's merged commit before it is pushed (ADR 0045).
		{Path: "verify.afterIntegrate", Op: StickyTrue, Type: TypeBool},
		// Checks run once more on the task's commit in a sandbox the agent
		// never used, and that run is the report (ADR 0051).
		{Path: "verify.freshSandbox", Op: StickyTrue, Type: TypeBool},
		// Protected paths and what touching one does (ADR 0040): fail is
		// stricter than review, and each listed role must approve.
		{Path: "verify.protectedPaths", Op: Superset, Type: TypeStringList},
		{Path: "verify.onProtectedChange", Op: Ordered, Type: TypeEnum, Levels: protectedChangeLevels},
		{Path: "verify.protectedReviewRoles", Op: Superset, Type: TypeStringList},
		// The runner scans the checkout before an agent starts (ADR 0054).
		{Path: "scan.onBaseSecret", Op: Ordered, Type: TypeEnum, Levels: baseSecretLevels},
		{Path: "budget.runUsdMax", Op: Ceiling, Type: TypeNumber},
		{Path: "budget.nodeUsdMax", Op: Ceiling, Type: TypeNumber},
		{Path: "approval.requiredForNodeTypes", Op: Superset, Type: TypeStringList},
		{Path: "approval.minApprovers", Op: Floor, Type: TypeInt},
		{Path: "approval.separationOfDuties", Op: StickyTrue, Type: TypeBool},
		// Approvals wait this long after the visit starts waiting and carry
		// a comment (ADR 0059).
		{Path: "approval.minReviewSeconds", Op: Floor, Type: TypeInt},
		{Path: "approval.commentRequired", Op: StickyTrue, Type: TypeBool},
		{Path: "sandbox.minIsolation", Op: Ordered, Type: TypeEnum, Levels: isolationLevels},
		{Path: "sandbox.egressAllow", Op: Subset, Type: TypeStringList},
		{Path: "evidence.required", Op: StickyTrue, Type: TypeBool},
		{Path: "artifacts.required", Op: Superset, Type: TypeStringList},
		{Path: "mcp.allowedServers", Op: Subset, Type: TypeStringList},
		{Path: "runner.allowedPools", Op: Subset, Type: TypeStringList},
		{Path: "runner.requiredLabels", Op: Superset, Type: TypeStringList},
		{Path: "skills.allowed", Op: Subset, Type: TypeStringList},
		{Path: "skills.required", Op: Superset, Type: TypeStringList},
		{Path: "skills.maxRiskTier", Op: Ceiling, Type: TypeInt},
		{Path: "skills.maxActive", Op: Ceiling, Type: TypeInt},
		{Path: "knowledge.allowedSources", Op: Subset, Type: TypeStringList},
		// The strictest classification wins: levels run from the most to
		// the least sensitive data a project may read (ADR 0026).
		{Path: "knowledge.maxClassification", Op: Ordered, Type: TypeEnum, Levels: classificationLevels},
		// Agents read only the passages pinned on their node, no search
		// on demand through the runner's MCP gateway (ADR 0026).
		{Path: "knowledge.requirePinned", Op: StickyTrue, Type: TypeBool},
		// Every agent task gets every document of these sources, such as
		// the approved lessons of its scope (ADR 0052).
		{Path: "knowledge.required", Op: Superset, Type: TypeStringList},
	}
}

// DefaultRegistry returns a registry with the v0.1 fields.
func DefaultRegistry() *Registry {
	r, err := NewRegistry(DefaultFields()...)
	if err != nil {
		panic(fmt.Sprintf("default policy fields are invalid: %v", err)) // programming error
	}
	return r
}

// FieldError reports an invalid policy field or value.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return fmt.Sprintf("policy field %s: %s", e.Field, e.Reason) }

// Flatten turns a nested policy section ({agent: {maxTurns: 40}}) into
// normalized values keyed by dotted path, rejecting unknown fields and bad types.
func (r *Registry) Flatten(section map[string]any) (map[string]any, error) {
	out := map[string]any{}
	if err := r.flatten("", section, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Registry) flatten(prefix string, m map[string]any, out map[string]any) error {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if f, ok := r.fields[path]; ok {
			v, err := normalize(f, m[k])
			if err != nil {
				return &FieldError{Field: path, Reason: err.Error()}
			}
			out[path] = v
			continue
		}
		if !r.isPrefix(path) {
			return &FieldError{Field: path, Reason: "unknown policy field"}
		}
		nested, ok := m[k].(map[string]any)
		if !ok {
			return &FieldError{Field: path, Reason: "must be an object"}
		}
		if err := r.flatten(path, nested, out); err != nil {
			return err
		}
	}
	return nil
}

func normalize(f Field, v any) (any, error) {
	switch f.Type {
	case TypeInt:
		n, ok := toFloat(v)
		if !ok || n != math.Trunc(n) {
			return nil, fmt.Errorf("must be an integer, got %v", v)
		}
		if n < 0 {
			return nil, fmt.Errorf("must not be negative, got %v", v)
		}
		return int64(n), nil
	case TypeNumber:
		n, ok := toFloat(v)
		if !ok {
			return nil, fmt.Errorf("must be a number, got %v", v)
		}
		if n < 0 {
			return nil, fmt.Errorf("must not be negative, got %v", v)
		}
		return n, nil
	case TypeBool:
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("must be a boolean, got %v", v)
		}
		return b, nil
	case TypeEnum:
		s, ok := v.(string)
		if !ok || !slices.Contains(f.Levels, s) {
			return nil, fmt.Errorf("must be one of %s, got %v", strings.Join(f.Levels, ", "), v)
		}
		return s, nil
	case TypeStringList:
		items, ok := v.([]any)
		if !ok {
			if ss, isStrings := v.([]string); isStrings {
				return uniqueSorted(ss), nil
			}
			return nil, fmt.Errorf("must be a list of strings, got %v", v)
		}
		ss := make([]string, 0, len(items))
		for _, it := range items {
			s, ok := it.(string)
			if !ok {
				return nil, fmt.Errorf("must be a list of strings, got element %v", it)
			}
			ss = append(ss, s)
		}
		return uniqueSorted(ss), nil
	default:
		return nil, fmt.Errorf("unsupported type %d", f.Type)
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func uniqueSorted(ss []string) []string {
	out := slices.Clone(ss)
	sort.Strings(out)
	return slices.Compact(out)
}
