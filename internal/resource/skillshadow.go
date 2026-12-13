package resource

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// skillsRequiredPath is the policy field a lower-scope Skill may not shadow.
const skillsRequiredPath = "skills.required"

// skill rejects a Skill whose name a policy layer above its scope requires
// (ADR 0025): names resolve nearest scope first, so a lower-scope Skill
// with that name would replace the one the organization requires.
func (a *admitter) skill(ctx context.Context) error {
	if err := a.checkSkillOwners(); err != nil {
		return err
	}
	if err := a.checkSkillSource(ctx); err != nil {
		return err
	}
	layers, err := a.layersAbove(ctx)
	if err != nil {
		return err
	}
	name := a.obj.Metadata.Name
	for _, l := range layers {
		req, err := a.requiredSkills(l.Body)
		if err != nil {
			return reject(a.obj.Ref(), ReasonInvalid, "spec", "%v", err)
		}
		if slices.Contains(req, name) {
			return reject(a.obj.Ref(), ReasonConflict, "metadata.name",
				"skill %q is required by %s (%s); a lower scope may not shadow it: change the Skill at the scope that provides it, or remove the requirement",
				name, l.Name, skillsRequiredPath)
		}
	}
	return nil
}

// layersAbove returns the policy layers strictly above the object's scope.
func (a *admitter) layersAbove(ctx context.Context) ([]policy.Layer, error) {
	switch a.scope.Type {
	case api.ScopeUnit:
		return a.l.unitLayers(ctx, a.scope.UnitPath[:len(a.scope.UnitPath)-1])
	case api.ScopeProject:
		layers, err := a.l.projectLayers(ctx, a.scope.Project)
		if err != nil {
			return nil, err
		}
		if n := len(layers); n > 0 && layers[n-1].Name == projectLayer(a.scope.Project) {
			layers = layers[:n-1]
		}
		return layers, nil
	default:
		return nil, nil
	}
}

// requiredSkills returns the mandatory skills.required of one layer.
func (a *admitter) requiredSkills(body api.PolicyBody) ([]string, error) {
	flat, err := a.policy.Flatten(body.Mandatory)
	if err != nil {
		return nil, err
	}
	req, _ := flat[skillsRequiredPath].([]string)
	return req, nil
}

// checkRequiredNotShadowed rejects a Policy whose mandatory skills.required
// names a Skill that already exists below the policy's scope.
func (a *admitter) checkRequiredNotShadowed(ctx context.Context, body api.PolicyBody) error {
	req, err := a.requiredSkills(body)
	if err != nil || len(req) == 0 || a.scope.Type == api.ScopeProject {
		return err // a project has no scope below it that holds Skills
	}
	for _, name := range req {
		rows, err := a.l.q.FindLiveByKindNameAnyScope(ctx, db.FindLiveByKindNameAnyScopeParams{Kind: api.KindSkill, Name: name})
		if err != nil {
			return fmt.Errorf("load skills named %q: %w", name, err)
		}
		for _, r := range rows {
			below, err := a.below(ctx, r.Scope)
			if err != nil {
				return err
			}
			if below {
				return reject(a.obj.Ref(), ReasonConflict, "spec.mandatory.skills.required",
					"skill %q is defined at %s, below this policy; requiring it here would let that copy shadow the required one: delete it first", name, r.Scope)
			}
		}
	}
	return nil
}

// below reports whether scope lies strictly under the admitter's org or unit scope.
func (a *admitter) below(ctx context.Context, scope string) (bool, error) {
	s, err := api.ParseScope(scope)
	if err != nil {
		return false, nil //nolint:nilerr // a malformed stored scope is not below anything
	}
	if s.Type == api.ScopeProject {
		proj, err := a.l.project(ctx, s.Project)
		if err != nil || proj == nil {
			return false, err
		}
		if s, err = api.ParseScope(proj.Metadata.Scope); err != nil {
			return false, nil //nolint:nilerr // see above
		}
		return a.scope.Type == api.ScopeOrg || hasPrefix(s.UnitPath, a.scope.UnitPath), nil
	}
	if s.Type != api.ScopeUnit {
		return false, nil
	}
	if a.scope.Type == api.ScopeOrg {
		return true, nil
	}
	return len(s.UnitPath) > len(a.scope.UnitPath) && hasPrefix(s.UnitPath, a.scope.UnitPath), nil
}

func hasPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

// checkSkillOwners accepts user ids and the unit:<path> and project:<name>
// group forms (ADR 0025).
func (a *admitter) checkSkillOwners() error {
	spec, err := api.DecodeSpec[api.SkillSpec](a.obj)
	if err != nil {
		return err
	}
	return a.checkOwners(spec.Owners)
}

// checkSkillSource accepts a Skill naming a source only when this server
// fetched the bundle with the Skill's digest from that source (ADR 0076):
// a Skill cannot claim a provenance the server did not see.
func (a *admitter) checkSkillSource(ctx context.Context) error {
	spec, err := api.DecodeSpec[api.SkillSpec](a.obj)
	if err != nil || spec.Source == nil {
		return err
	}
	ref := a.obj.Ref()
	if err := spec.Source.Check(); err != nil {
		return reject(ref, ReasonInvalid, "spec.source", "%v", err)
	}
	if spec.Digest == "" {
		return reject(ref, ReasonInvalid, "spec.digest", "a Skill with a source needs the bundle digest it resolves to")
	}
	src := spec.Source.String()
	_, err = a.l.q.GetSkillBundleSource(ctx, db.GetSkillBundleSourceParams{Digest: spec.Digest, Source: src})
	if errors.Is(err, pgx.ErrNoRows) {
		return reject(ref, ReasonInvalid, "spec.source", "bundle %s was not fetched from %s by this server; apply the Skill through the API so the server fetches it", spec.Digest, src)
	}
	if err != nil {
		return fmt.Errorf("load skill bundle source: %w", err)
	}
	return nil
}

// checkOwners rejects owner entries other than a user id, unit:<path> or
// project:<name>.
func (a *admitter) checkOwners(owners []string) error {
	for i, o := range owners {
		if !strings.Contains(o, ":") {
			continue
		}
		rest, ok := strings.CutPrefix(o, ownerUnitPrefix)
		if !ok {
			rest, ok = strings.CutPrefix(o, ownerProjectPrefix)
		}
		if !ok || rest == "" {
			return reject(a.obj.Ref(), ReasonInvalid, fmt.Sprintf("spec.owners[%d]", i),
				"%q: an owner is a user id, unit:<path> (that unit's admins) or project:<name> (that project's owners)", o)
		}
	}
	return nil
}
