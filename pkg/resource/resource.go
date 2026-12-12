// Package resource holds the public resource types and their JSON Schemas (DESIGN §6).
package resource

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// APIVersion is the only resource API version in v0.1.
const APIVersion = "bloomery.dev/v1alpha1"

// Kind names (DESIGN §6.1).
const (
	KindOrganization    = "Organization"
	KindUnit            = "Unit"
	KindProject         = "Project"
	KindPolicy          = "Policy"
	KindPack            = "Pack"
	KindWorkflow        = "Workflow"
	KindAgentProfile    = "AgentProfile"
	KindSandboxTemplate = "SandboxTemplate"
	KindDataPlan        = "DataPlan"
	KindRunnerPool      = "RunnerPool"
	KindSkill           = "Skill"
	KindMcpServer       = "McpServer"
	KindWebhook         = "Webhook"
	KindPluginInstall   = "PluginInstall"
	KindKnowledgeSource = "KnowledgeSource"
)

// namePattern is a DNS label: lowercase alphanumerics and '-', at most 63 chars.
const namePattern = `^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`

var nameRE = regexp.MustCompile(namePattern)

// ValidName reports whether s is a valid resource name (a DNS label).
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Metadata identifies a resource. (Kind, Scope, Name) is unique.
type Metadata struct {
	Name   string            `json:"name" jsonschema:"required,maxLength=63,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	Scope  string            `json:"scope,omitempty" jsonschema:"description=org | unit/<path> | project/<name>; empty for Organization"`
	Labels map[string]string `json:"labels,omitempty"`
}

// Object is a resource whose spec has not been decoded into its kind's Go type.
type Object struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   Metadata        `json:"metadata"`
	Spec       json.RawMessage `json:"spec"`
}

// Ref returns "Kind scope/name" for messages.
func (o Object) Ref() string {
	if o.Metadata.Scope == "" {
		return o.Kind + " " + o.Metadata.Name
	}
	return fmt.Sprintf("%s %s/%s", o.Kind, o.Metadata.Scope, o.Metadata.Name)
}

// DecodeSpec decodes the object's spec into its kind's Go type.
func DecodeSpec[T any](o Object) (T, error) {
	var spec T
	if err := json.Unmarshal(o.Spec, &spec); err != nil {
		return spec, fmt.Errorf("decode %s spec: %w", o.Kind, err)
	}
	return spec, nil
}

// ScopeType is the level a scope points at.
type ScopeType int

// Scope types, from the top of the tree down.
const (
	ScopeNone ScopeType = iota // Organization only
	ScopeOrg
	ScopeUnit
	ScopeProject
)

func (t ScopeType) String() string {
	switch t {
	case ScopeNone:
		return "none"
	case ScopeOrg:
		return "org"
	case ScopeUnit:
		return "unit"
	case ScopeProject:
		return "project"
	default:
		return fmt.Sprintf("ScopeType(%d)", int(t))
	}
}

// Scope is a parsed metadata.scope.
//
//	""                 → ScopeNone
//	"org"              → ScopeOrg
//	"unit/a/b"         → ScopeUnit, UnitPath [a b] (Unit "b" whose own scope is unit/a)
//	"project/core"     → ScopeProject, Project "core" (project names are unique per installation)
type Scope struct {
	Type     ScopeType
	UnitPath []string
	Project  string
}

// ParseScope parses metadata.scope.
func ParseScope(s string) (Scope, error) {
	switch {
	case s == "":
		return Scope{Type: ScopeNone}, nil
	case s == "org":
		return Scope{Type: ScopeOrg}, nil
	case strings.HasPrefix(s, "unit/"):
		path := strings.Split(strings.TrimPrefix(s, "unit/"), "/")
		for _, seg := range path {
			if !nameRE.MatchString(seg) {
				return Scope{}, fmt.Errorf("invalid scope %q: unit path segment %q is not a valid name", s, seg)
			}
		}
		return Scope{Type: ScopeUnit, UnitPath: path}, nil
	case strings.HasPrefix(s, "project/"):
		name := strings.TrimPrefix(s, "project/")
		if !nameRE.MatchString(name) {
			return Scope{}, fmt.Errorf("invalid scope %q: %q is not a valid project name", s, name)
		}
		return Scope{Type: ScopeProject, Project: name}, nil
	default:
		return Scope{}, fmt.Errorf("invalid scope %q: want org, unit/<path> or project/<name>", s)
	}
}

// String formats the scope back to its metadata form.
func (s Scope) String() string {
	switch s.Type {
	case ScopeOrg:
		return "org"
	case ScopeUnit:
		return "unit/" + strings.Join(s.UnitPath, "/")
	case ScopeProject:
		return "project/" + s.Project
	default:
		return ""
	}
}

// UnitScope returns the scope of the unit at path (nil path means the org).
func UnitScope(path []string) Scope {
	if len(path) == 0 {
		return Scope{Type: ScopeOrg}
	}
	return Scope{Type: ScopeUnit, UnitPath: append([]string(nil), path...)}
}

// ChildUnitPath returns the unit path a Unit named name creates when placed in scope s.
func (s Scope) ChildUnitPath(name string) []string {
	return append(append([]string(nil), s.UnitPath...), name)
}
