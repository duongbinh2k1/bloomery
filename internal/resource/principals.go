package resource

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/duongbinh2k1/bloomery/internal/authz"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// maxGroupName bounds a group name in a role list; providers send names
// or ids well under it.
const maxGroupName = 256

// checkPrincipals rejects malformed group:<name> entries in the role lists
// of a resource (ADR 0043). Other entries are user ids or, for owners,
// unit:/project: references, checked where they are used.
func (a *admitter) checkPrincipals() error {
	lists, err := roleLists(a.obj)
	if err != nil {
		return reject(a.obj.Ref(), ReasonInvalid, "spec", "%v", err)
	}
	var problems []Problem
	for _, path := range slices.Sorted(maps.Keys(lists)) {
		for i, e := range lists[path] {
			g, ok := strings.CutPrefix(e, authz.GroupPrefix)
			if !ok {
				continue
			}
			if msg := checkGroupName(g); msg != "" {
				problems = append(problems, Problem{Path: fmt.Sprintf("%s[%d]", path, i), Message: msg})
			}
		}
	}
	if len(problems) > 0 {
		return &AdmissionError{Ref: a.obj.Ref(), Reason: ReasonInvalid, Problems: problems}
	}
	return nil
}

func checkGroupName(g string) string {
	switch {
	case g == "":
		return "group: needs a group name"
	case len(g) > maxGroupName:
		return fmt.Sprintf("group name longer than %d bytes", maxGroupName)
	case strings.TrimSpace(g) != g:
		return "group name has leading or trailing spaces"
	case strings.ContainsFunc(g, unicode.IsControl):
		return "group name has control characters"
	}
	return ""
}

// roleLists are the role lists of obj by spec path.
func roleLists(obj api.Object) (map[string][]string, error) {
	out := map[string][]string{}
	switch obj.Kind {
	case api.KindOrganization:
		spec, err := api.DecodeSpec[api.OrganizationSpec](obj)
		out["spec.admins"] = spec.Admins
		return out, err
	case api.KindUnit:
		spec, err := api.DecodeSpec[api.UnitSpec](obj)
		out["spec.admins"] = spec.Admins
		return out, err
	case api.KindProject:
		spec, err := api.DecodeSpec[api.ProjectSpec](obj)
		out["spec.owners"], out["spec.members"], out["spec.viewers"] = spec.Owners, spec.Members, spec.Viewers
		for role, holders := range spec.JobRoles {
			out["spec.jobRoles."+role] = holders
		}
		return out, err
	case api.KindSkill:
		spec, err := api.DecodeSpec[api.SkillSpec](obj)
		out["spec.owners"] = spec.Owners
		return out, err
	case api.KindMcpServer:
		spec, err := api.DecodeSpec[api.McpServerSpec](obj)
		out["spec.owners"] = spec.Owners
		return out, err
	}
	return out, nil
}
