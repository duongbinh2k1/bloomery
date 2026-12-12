package scim

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// PatchOp is one PATCH operation (RFC 7644 §3.5.2).
type PatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

const (
	userSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	groupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"
)

// attr is an attribute name or path as compared: without the core schema
// prefix, lowercased (RFC 7643 §2.1: attribute names are case-insensitive).
func attr(name, schema string) string {
	name = strings.TrimSpace(name)
	if len(name) > len(schema)+1 && strings.EqualFold(name[:len(schema)+1], schema+":") {
		name = name[len(schema)+1:]
	}
	return strings.ToLower(name)
}

// fields maps an object's attribute names, as compared, to their values.
func fields(raw json.RawMessage, schema string) (map[string]json.RawMessage, *Error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, errorf(400, "invalidSyntax", "expected a JSON object")
	}
	out := make(map[string]json.RawMessage, len(obj))
	for k, v := range obj {
		out[attr(k, schema)] = v
	}
	return out, nil
}

func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || string(t) == "null"
}

// str reads a string attribute; null is empty.
func str(raw json.RawMessage, name string) (string, *Error) {
	if isNull(raw) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", errorf(400, "invalidValue", "%s must be a string", name)
	}
	return s, nil
}

// boolean reads a boolean attribute. Entra ID sends "True" and "False" as
// strings, so those are accepted too.
func boolean(raw json.RawMessage, name string) (bool, *Error) {
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return false, errorf(400, "invalidValue", "%s must be a boolean", name)
}

// ParseUser reads a User resource (POST, PUT). Attributes Bloomery does not
// keep are ignored; active defaults to true.
func ParseUser(raw json.RawMessage) (UserInput, error) {
	f, e := fields(raw, userSchema)
	if e != nil {
		return UserInput{}, e
	}
	in := UserInput{Active: true}
	if err := setUser(&in, f); err != nil {
		return UserInput{}, err
	}
	return in, nil
}

// setUser sets the kept attributes present in f on in; a null active
// leaves it unchanged.
func setUser(in *UserInput, f map[string]json.RawMessage) *Error {
	var e *Error
	if v, ok := f["username"]; ok {
		if in.UserName, e = str(v, "userName"); e != nil {
			return e
		}
	}
	if v, ok := f["externalid"]; ok {
		if in.ExternalID, e = str(v, "externalId"); e != nil {
			return e
		}
	}
	if v, ok := f["displayname"]; ok {
		if in.DisplayName, e = str(v, "displayName"); e != nil {
			return e
		}
	}
	if v, ok := f["active"]; ok && !isNull(v) {
		if in.Active, e = boolean(v, "active"); e != nil {
			return e
		}
	}
	return nil
}

func opName(op PatchOp) (string, *Error) {
	switch o := strings.ToLower(strings.TrimSpace(op.Op)); o {
	case "add", "replace", "remove":
		return o, nil
	default:
		return "", errorf(400, "invalidSyntax", "unknown PATCH op %q", op.Op)
	}
}

// patchUser applies ops to cur. Paths of attributes Bloomery does not keep
// are accepted and ignored.
func patchUser(cur UserInput, ops []PatchOp) (UserInput, error) {
	for _, op := range ops {
		o, e := opName(op)
		if e != nil {
			return cur, e
		}
		path := attr(op.Path, userSchema)
		if path == "" {
			if o == "remove" {
				return cur, errorf(400, "noTarget", "remove needs a path")
			}
			f, e := fields(op.Value, userSchema)
			if e != nil {
				return cur, e
			}
			if e := setUser(&cur, f); e != nil {
				return cur, e
			}
			continue
		}
		switch path {
		case "username", "active":
			if o == "remove" || isNull(op.Value) {
				return cur, errorf(400, "mutability", "%s cannot be removed", op.Path)
			}
		case "externalid", "displayname":
		default:
			continue
		}
		val := op.Value
		if o == "remove" {
			val = nil
		}
		if e := setUser(&cur, map[string]json.RawMessage{path: val}); e != nil {
			return cur, e
		}
	}
	return cur, nil
}

// ParseGroup reads a Group resource (POST, PUT).
func ParseGroup(raw json.RawMessage) (GroupInput, error) {
	f, e := fields(raw, groupSchema)
	if e != nil {
		return GroupInput{}, e
	}
	var in GroupInput
	if in.DisplayName, e = str(f["displayname"], "displayName"); e != nil {
		return in, e
	}
	if in.ExternalID, e = str(f["externalid"], "externalId"); e != nil {
		return in, e
	}
	if in.Members, e = memberValues(f["members"]); e != nil {
		return in, e
	}
	return in, nil
}

// memberValues reads a members array: [{"value": "<user id>"}, ...].
func memberValues(raw json.RawMessage) ([]string, *Error) {
	if isNull(raw) {
		return nil, nil
	}
	var ms []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &ms); err != nil {
		var one struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(raw, &one) != nil {
			return nil, errorf(400, "invalidValue", `members must be [{"value": "<user id>"}]`)
		}
		ms = append(ms, one)
	}
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		if m.Value == "" {
			return nil, errorf(400, "invalidValue", "a member has no value")
		}
		out = append(out, m.Value)
	}
	return out, nil
}

// memberFilter matches the path Entra ID removes one member with.
var memberFilter = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+"([^"\\]+)"\s*\]$`)

// patchGroup applies ops to cur.
func patchGroup(cur groupState, ops []PatchOp) (groupState, error) {
	for _, op := range ops {
		o, e := opName(op)
		if e != nil {
			return cur, e
		}
		path := attr(op.Path, groupSchema)
		if m := memberFilter.FindStringSubmatch(strings.TrimSpace(op.Path)); m != nil {
			if o != "remove" {
				return cur, errorf(400, "invalidPath", "only remove may target one member")
			}
			cur.removeMembers([]string{m[1]})
			continue
		}
		if path == "" {
			if o == "remove" {
				return cur, errorf(400, "noTarget", "remove needs a path")
			}
			f, e := fields(op.Value, groupSchema)
			if e != nil {
				return cur, e
			}
			for k, v := range f {
				if e := cur.apply(o, k, v); e != nil {
					return cur, e
				}
			}
			continue
		}
		if e := cur.apply(o, path, op.Value); e != nil {
			return cur, e
		}
	}
	return cur, nil
}

// apply applies op on attribute path with value v.
func (g *groupState) apply(op, path string, v json.RawMessage) *Error {
	var e *Error
	switch path {
	case "displayname":
		if op == "remove" {
			return errorf(400, "mutability", "displayName cannot be removed")
		}
		g.DisplayName, e = str(v, "displayName")
	case "externalid":
		g.ExternalID = ""
		if op != "remove" {
			g.ExternalID, e = str(v, "externalId")
		}
	case "members":
		var ids []string
		if ids, e = memberValues(v); e != nil {
			return e
		}
		switch {
		case op == "replace", op == "remove" && ids == nil:
			g.set, g.Members, g.add, g.remove = true, ids, nil, nil
		case op == "add":
			g.addMembers(ids)
		default:
			g.removeMembers(ids)
		}
	}
	return e // other attributes are not kept
}

func (g *groupState) addMembers(ids []string) {
	if g.set {
		for _, id := range ids {
			if !slices.Contains(g.Members, id) {
				g.Members = append(g.Members, id)
			}
		}
		return
	}
	g.remove = slices.DeleteFunc(g.remove, func(x string) bool { return slices.Contains(ids, x) })
	g.add = append(g.add, ids...)
}

func (g *groupState) removeMembers(ids []string) {
	drop := func(x string) bool { return slices.Contains(ids, x) }
	if g.set {
		g.Members = slices.DeleteFunc(g.Members, drop)
		return
	}
	g.add = slices.DeleteFunc(g.add, drop)
	g.remove = append(g.remove, ids...)
}
