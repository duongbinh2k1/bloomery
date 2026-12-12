package resource

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/jackc/pgx/v5/pgtype"
)

// Knowledge source sync bounds (ADR 0026).
const (
	DefaultKnowledgeSync = time.Hour
	MinKnowledgeSync     = 5 * time.Minute
)

// KnowledgeSyncEvery is how often a source is read again.
func KnowledgeSyncEvery(spec api.KnowledgeSourceSpec) (time.Duration, error) {
	if spec.Sync == nil || spec.Sync.Every == "" {
		return DefaultKnowledgeSync, nil
	}
	return time.ParseDuration(spec.Sync.Every)
}

// knowledgeSource checks what the schema cannot: the sync interval and
// the scopes it is shared with. The connector checks its config in an
// admission hook, since connectors are configured on the server.
func (a *admitter) knowledgeSource() error {
	ref := a.obj.Ref()
	spec, err := api.DecodeSpec[api.KnowledgeSourceSpec](a.obj)
	if err != nil {
		return reject(ref, ReasonInvalid, "spec", "%v", err)
	}
	every, err := KnowledgeSyncEvery(spec)
	if err != nil || every < MinKnowledgeSync {
		return reject(ref, ReasonInvalid, "spec.sync.every", "must be a duration of at least %s", MinKnowledgeSync)
	}
	for i, s := range spec.SharedWith {
		sc, err := api.ParseScope(s)
		if err != nil || (sc.Type != api.ScopeUnit && sc.Type != api.ScopeProject) {
			return reject(ref, ReasonInvalid, "spec.sharedWith", "entry %d (%q) must be unit/<path> or project/<name>", i, s)
		}
	}
	return nil
}

// KnowledgeSource is a live source a project can see (ADR 0026).
type KnowledgeSource struct {
	ID         pgtype.UUID
	Scope      string
	Name       string
	Generation int64
	Spec       api.KnowledgeSourceSpec
	// Shared is true when the project sees it through spec.sharedWith.
	Shared bool
}

// KnowledgeSources lists the sources visible from project, by name: the
// nearest scope wins, and a name no visible scope defines may come from
// the one source whose sharedWith names a scope the project sees.
// Policy is not applied here.
func (s *Service) KnowledgeSources(ctx context.Context, project string) ([]KnowledgeSource, error) {
	l := &loader{q: s.store.Queries()}
	visible, err := l.visibleScopes(ctx, api.Scope{Type: api.ScopeProject, Project: project})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	rows, err := l.q.ListLiveByKind(ctx, api.KindKnowledgeSource)
	if err != nil {
		return nil, fmt.Errorf("list knowledge sources: %w", err)
	}
	near := map[string]int{} // name → index in visible of the nearest definition
	shared := map[string][]KnowledgeSource{}
	var out []KnowledgeSource
	for _, r := range rows {
		spec, err := api.DecodeSpec[api.KnowledgeSourceSpec](toObject(r))
		if err != nil {
			return nil, fmt.Errorf("decode knowledge source %s/%s: %w", r.Scope, r.Name, err)
		}
		src := KnowledgeSource{ID: r.ID, Scope: r.Scope, Name: r.Name, Generation: r.Generation, Spec: spec}
		if i := slices.Index(visible, r.Scope); i >= 0 {
			if j, seen := near[r.Name]; !seen || i < j {
				near[r.Name] = i
				out = slices.DeleteFunc(out, func(o KnowledgeSource) bool { return o.Name == r.Name })
				out = append(out, src)
			}
			continue
		}
		if slices.ContainsFunc(spec.SharedWith, func(sc string) bool { return slices.Contains(visible, sc) }) {
			src.Shared = true
			shared[r.Name] = append(shared[r.Name], src)
		}
	}
	for name, srcs := range shared {
		if _, defined := near[name]; defined {
			continue
		}
		if len(srcs) > 1 {
			scopes := make([]string, len(srcs))
			for i, s := range srcs {
				scopes[i] = s.Scope
			}
			return nil, reject("project/"+project, ReasonConflict, "", "knowledge source %q is shared with project %s from several scopes %v; define it closer to the project", name, project, scopes)
		}
		out = append(out, srcs[0])
	}
	slices.SortFunc(out, func(a, b KnowledgeSource) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
