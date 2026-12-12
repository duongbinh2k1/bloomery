package resource

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"
	validator "github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// kindInfo is static, immutable metadata about a kind.
type kindInfo struct {
	scopes []ScopeType
	spec   func() any
	// applyOrder sorts a batch so referenced resources are applied first.
	applyOrder int
}

var kinds = map[string]kindInfo{
	KindOrganization:    {scopes: []ScopeType{ScopeNone}, spec: func() any { return OrganizationSpec{} }, applyOrder: 0},
	KindUnit:            {scopes: []ScopeType{ScopeOrg, ScopeUnit}, spec: func() any { return UnitSpec{} }, applyOrder: 1},
	KindPack:            {scopes: []ScopeType{ScopeOrg, ScopeUnit}, spec: func() any { return PackSpec{} }, applyOrder: 2},
	KindProject:         {scopes: []ScopeType{ScopeUnit}, spec: func() any { return ProjectSpec{} }, applyOrder: 3},
	KindPolicy:          {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return PolicySpec{} }, applyOrder: 4},
	KindSkill:           {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return SkillSpec{} }, applyOrder: 5},
	KindMcpServer:       {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return McpServerSpec{} }, applyOrder: 5},
	KindKnowledgeSource: {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return KnowledgeSourceSpec{} }, applyOrder: 5},
	KindAgentProfile:    {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return AgentProfileSpec{} }, applyOrder: 6},
	KindSandboxTemplate: {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return SandboxTemplateSpec{} }, applyOrder: 6},
	KindDataPlan:        {scopes: []ScopeType{ScopeProject}, spec: func() any { return DataPlanSpec{} }, applyOrder: 6},
	KindRunnerPool:      {scopes: []ScopeType{ScopeOrg, ScopeUnit}, spec: func() any { return RunnerPoolSpec{} }, applyOrder: 6},
	KindWebhook:         {scopes: []ScopeType{ScopeOrg, ScopeUnit, ScopeProject}, spec: func() any { return WebhookSpec{} }, applyOrder: 6},
	KindPluginInstall:   {scopes: []ScopeType{ScopeOrg}, spec: func() any { return PluginInstallSpec{} }, applyOrder: 6},
	KindWorkflow:        {scopes: []ScopeType{ScopeProject}, spec: func() any { return WorkflowSpec{} }, applyOrder: 7},
}

// Kinds returns every kind name, sorted.
func Kinds() []string {
	out := make([]string, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsKind reports whether kind is a known kind.
func IsKind(kind string) bool {
	_, ok := kinds[kind]
	return ok
}

// AllowedScopes returns the scope types a kind may be placed in.
func AllowedScopes(kind string) []ScopeType {
	return slices.Clone(kinds[kind].scopes)
}

// SortForApply orders objects so that dependencies come first: by kind, then
// Units by depth (parents before children), then by scope and name.
func SortForApply(objs []Object) {
	sort.SliceStable(objs, func(i, j int) bool {
		a, b := objs[i], objs[j]
		if oa, ob := kinds[a.Kind].applyOrder, kinds[b.Kind].applyOrder; oa != ob {
			return oa < ob
		}
		if da, db := strings.Count(a.Metadata.Scope, "/"), strings.Count(b.Metadata.Scope, "/"); da != db {
			return da < db
		}
		if a.Metadata.Scope != b.Metadata.Scope {
			return a.Metadata.Scope < b.Metadata.Scope
		}
		return a.Metadata.Name < b.Metadata.Name
	})
}

// envelope is reflected once per kind; the kind enum is patched in afterwards.
type envelope[S any] struct {
	APIVersion string   `json:"apiVersion" jsonschema:"required"`
	Kind       string   `json:"kind" jsonschema:"required"`
	Metadata   Metadata `json:"metadata" jsonschema:"required"`
	Spec       S        `json:"spec" jsonschema:"required"`
}

type compiledKind struct {
	schemaJSON []byte
	schema     *validator.Schema
}

var compiledKinds = sync.OnceValues(func() (map[string]compiledKind, error) {
	out := make(map[string]compiledKind, len(kinds))
	for kind := range kinds {
		raw, err := buildSchema(kind)
		if err != nil {
			return nil, fmt.Errorf("schema for %s: %w", kind, err)
		}
		doc, err := validator.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("schema for %s: %w", kind, err)
		}
		c := validator.NewCompiler()
		url := "https://bloomery.dev/schemas/" + kind + ".json"
		if err := c.AddResource(url, doc); err != nil {
			return nil, fmt.Errorf("schema for %s: %w", kind, err)
		}
		sch, err := c.Compile(url)
		if err != nil {
			return nil, fmt.Errorf("schema for %s: %w", kind, err)
		}
		out[kind] = compiledKind{schemaJSON: raw, schema: sch}
	}
	return out, nil
})

func buildSchema(kind string) ([]byte, error) {
	r := &jsonschema.Reflector{
		RequiredFromJSONSchemaTags: true,
		ExpandedStruct:             true,
	}
	var s *jsonschema.Schema
	switch spec := kinds[kind].spec().(type) {
	case OrganizationSpec:
		s = r.Reflect(&envelope[OrganizationSpec]{Spec: spec})
	case UnitSpec:
		s = r.Reflect(&envelope[UnitSpec]{Spec: spec})
	case ProjectSpec:
		s = r.Reflect(&envelope[ProjectSpec]{Spec: spec})
	case PolicySpec:
		s = r.Reflect(&envelope[PolicySpec]{Spec: spec})
	case PackSpec:
		s = r.Reflect(&envelope[PackSpec]{Spec: spec})
	case WorkflowSpec:
		s = r.Reflect(&envelope[WorkflowSpec]{Spec: spec})
	case AgentProfileSpec:
		s = r.Reflect(&envelope[AgentProfileSpec]{Spec: spec})
	case SandboxTemplateSpec:
		s = r.Reflect(&envelope[SandboxTemplateSpec]{Spec: spec})
	case DataPlanSpec:
		s = r.Reflect(&envelope[DataPlanSpec]{Spec: spec})
	case RunnerPoolSpec:
		s = r.Reflect(&envelope[RunnerPoolSpec]{Spec: spec})
	case SkillSpec:
		s = r.Reflect(&envelope[SkillSpec]{Spec: spec})
	case McpServerSpec:
		s = r.Reflect(&envelope[McpServerSpec]{Spec: spec})
	case KnowledgeSourceSpec:
		s = r.Reflect(&envelope[KnowledgeSourceSpec]{Spec: spec})
	case WebhookSpec:
		s = r.Reflect(&envelope[WebhookSpec]{Spec: spec})
	case PluginInstallSpec:
		s = r.Reflect(&envelope[PluginInstallSpec]{Spec: spec})
	default:
		return nil, fmt.Errorf("no spec type for kind %s", kind)
	}
	s.ID = jsonschema.ID("https://bloomery.dev/schemas/" + kind + ".json")
	s.Title = kind
	if p, ok := s.Properties.Get("apiVersion"); ok {
		p.Enum = []any{APIVersion}
	}
	if p, ok := s.Properties.Get("kind"); ok {
		p.Enum = []any{kind}
	}
	return json.MarshalIndent(s, "", "  ")
}

// Schema returns the JSON Schema of a kind (for `bloomery schema export`).
func Schema(kind string) ([]byte, error) {
	compiled, err := compiledKinds()
	if err != nil {
		return nil, err
	}
	c, ok := compiled[kind]
	if !ok {
		return nil, fmt.Errorf("unknown kind %q", kind)
	}
	return slices.Clone(c.schemaJSON), nil
}

// ValidationError lists every schema violation of a document.
type ValidationError struct {
	Ref    string
	Causes []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: invalid: %s", e.Ref, strings.Join(e.Causes, "; "))
}

// Parse validates a decoded JSON document (maps, slices, float64/json.Number,
// strings, bools) against its kind's schema and the scope rules, and returns
// the object with its raw spec.
func Parse(doc map[string]any) (Object, error) {
	kind, _ := doc["kind"].(string)
	if !IsKind(kind) {
		return Object{}, fmt.Errorf("unknown kind %q (known: %s)", kind, strings.Join(Kinds(), ", "))
	}
	compiled, err := compiledKinds()
	if err != nil {
		return Object{}, err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return Object{}, fmt.Errorf("encode document: %w", err)
	}
	inst, err := validator.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return Object{}, fmt.Errorf("decode document: %w", err)
	}
	var obj Object
	if err := json.Unmarshal(raw, &obj); err != nil {
		return Object{}, fmt.Errorf("decode %s: %w", kind, err)
	}
	if err := compiled[kind].schema.Validate(inst); err != nil {
		var ve *validator.ValidationError
		if errors.As(err, &ve) {
			return Object{}, &ValidationError{Ref: obj.Ref(), Causes: flattenCauses(ve)}
		}
		return Object{}, fmt.Errorf("%s: validate: %w", obj.Ref(), err)
	}
	if err := checkScope(obj); err != nil {
		return Object{}, err
	}
	return obj, nil
}

func checkScope(obj Object) error {
	scope, err := ParseScope(obj.Metadata.Scope)
	if err != nil {
		return fmt.Errorf("%s: %w", obj.Ref(), err)
	}
	if !slices.Contains(kinds[obj.Kind].scopes, scope.Type) {
		allowed := make([]string, 0, len(kinds[obj.Kind].scopes))
		for _, t := range kinds[obj.Kind].scopes {
			allowed = append(allowed, t.String())
		}
		return fmt.Errorf("%s: scope type %s is not allowed for %s (allowed: %s)",
			obj.Ref(), scope.Type, obj.Kind, strings.Join(allowed, ", "))
	}
	return nil
}

// flattenCauses turns the validator's error tree into "path: message" leaves.
func flattenCauses(ve *validator.ValidationError) []string {
	printer := message.NewPrinter(language.English)
	var out []string
	var walk func(e *validator.ValidationError)
	walk = func(e *validator.ValidationError) {
		if len(e.Causes) == 0 {
			path := "/" + strings.Join(e.InstanceLocation, "/")
			out = append(out, fmt.Sprintf("%s: %s", path, e.ErrorKind.LocalizedString(printer)))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	sort.Strings(out)
	return out
}
