package scim

import (
	"encoding/json"
	"slices"
	"strings"
)

// Filter is a list filter: attribute (as compared) to the value it must
// equal. Only `eq` joined by `and` is supported, which is what identity
// providers send (ADR 0048).
type Filter map[string]string

// ParseFilter reads filter for the attributes allowed, as compared.
func ParseFilter(filter string, schema string, allowed ...string) (Filter, error) {
	f := Filter{}
	rest := strings.TrimSpace(filter)
	for rest != "" {
		name, after, ok := strings.Cut(rest, " ")
		if !ok {
			return nil, invalidFilter(filter)
		}
		op, after, ok := strings.Cut(strings.TrimLeft(after, " "), " ")
		if !ok || !strings.EqualFold(op, "eq") {
			return nil, errorf(400, "invalidFilter", "only eq is supported: %q", filter)
		}
		value, after, ok := quoted(strings.TrimLeft(after, " "))
		if !ok {
			return nil, invalidFilter(filter)
		}
		key := attr(name, schema)
		if !slices.Contains(allowed, key) {
			return nil, errorf(400, "invalidFilter", "filtering on %s is not supported", name)
		}
		if old, seen := f[key]; seen && old != value {
			return nil, errorf(400, "invalidFilter", "%s is compared twice", name)
		}
		f[key] = value
		rest = strings.TrimSpace(after)
		if rest == "" {
			break
		}
		join, after, _ := strings.Cut(rest, " ")
		if !strings.EqualFold(join, "and") {
			return nil, errorf(400, "invalidFilter", "only and joins comparisons: %q", filter)
		}
		rest = strings.TrimSpace(after)
		if rest == "" {
			return nil, invalidFilter(filter)
		}
	}
	return f, nil
}

func invalidFilter(filter string) *Error {
	return errorf(400, "invalidFilter", "cannot parse filter %q", filter)
}

// quoted reads a JSON string at the start of s and returns it and the rest.
func quoted(s string) (string, string, bool) {
	if !strings.HasPrefix(s, `"`) {
		return "", "", false
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			var v string
			if json.Unmarshal([]byte(s[:i+1]), &v) != nil {
				return "", "", false
			}
			return v, s[i+1:], true
		}
	}
	return "", "", false
}
