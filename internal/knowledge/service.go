// Package knowledge keeps the documents of KnowledgeSource resources
// searchable and answers searches with the caller's permissions (ADR
// 0026): a project sees the sources of its scopes and those shared with
// it, narrowed by policy knowledge.allowedSources and
// knowledge.maxClassification. Filtering happens in the index query.
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	pk "github.com/duongbinh2k1/bloomery/pkg/plugin/knowledge"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Search bounds.
const (
	DefaultLimit   = api.DefaultKnowledgePassages
	MaxLimit       = 50
	MaxQueryLength = api.MaxKnowledgeQueryBytes
)

// Policy fields read here (ADR 0026).
const (
	policyAllowedSources    = "knowledge.allowedSources"
	policyMaxClassification = "knowledge.maxClassification"
	policyRequirePinned     = "knowledge.requirePinned"
)

// MaxDocumentChunks bounds what Document returns: about 96 KB of text.
const MaxDocumentChunks = 64

// Service serves searches and runs the sync loop.
type Service struct {
	store      *store.Store
	resources  *resource.Service
	authz      authz.Authorizer
	connectors Connectors
	log        *slog.Logger
	now        func() time.Time
}

// New returns a service. connectors are the server's configured
// connectors by name; now defaults to time.Now.
func New(st *store.Store, resources *resource.Service, az authz.Authorizer, connectors Connectors, log *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if az == nil {
		az = authz.AllowAll{}
	}
	return &Service{store: st, resources: resources, authz: az, connectors: connectors, log: log, now: now}
}

// Connectors are the server's configured connectors by name. The name
// "lessons" is the builtin LessonsConnector and cannot be configured.
type Connectors map[string]pk.Connector

// Admit checks a KnowledgeSource's connector and config at apply time; it
// is a resource admission hook.
func (cs Connectors) Admit(_ context.Context, obj api.Object) error {
	if obj.Kind != api.KindKnowledgeSource {
		return nil
	}
	spec, err := api.DecodeSpec[api.KnowledgeSourceSpec](obj)
	if err != nil {
		return err
	}
	if spec.Connector == LessonsConnector {
		if len(spec.Config) > 0 {
			return errors.New("the builtin lessons connector takes no config")
		}
		return nil
	}
	c, err := cs.get(spec.Connector)
	if err != nil {
		return err
	}
	return c.Validate(plugin.Config(spec.Config))
}

func (cs Connectors) get(name string) (pk.Connector, error) {
	c, ok := cs[name]
	if !ok {
		names := []string{LessonsConnector}
		for n := range cs {
			names = append(names, n)
		}
		slices.Sort(names)
		return nil, fmt.Errorf("knowledge connector %q is not configured on this server (knowledge.connectors: %v)", name, names)
	}
	return c, nil
}

// Query is a search in a project.
type Query struct {
	Project string
	Text    string
	// Sources narrows the search to these source names; empty means every
	// source the project may read.
	Sources []string
	// Limit is the number of passages (DefaultLimit when 0).
	Limit int
	// TaskPolicy is a task's frozen effective policy (with its Node
	// layer). Its knowledge fields narrow the project's current policy;
	// they never widen it.
	TaskPolicy map[string]any
	// OnDemand marks a search an agent makes while it runs (the runner's
	// bloomery-knowledge MCP server); knowledge.requirePinned refuses it.
	OnDemand bool
}

// Passage is one chunk that matched, with where it comes from.
type Passage struct {
	Source  string // the source's name
	Scope   string // the source's scope
	DocID   string
	Title   string
	URI     string
	Version string
	// Digest is the sha256 of the document's text when it was indexed.
	Digest  string
	Heading string
	Text    string
	Score   float64
}

// Search returns the passages that best match q among the sources the
// project may read. The actor must be allowed to start runs in the
// project: an agent's search reads what the runs of its triggering user
// may read.
func (s *Service) Search(ctx context.Context, actor string, q Query) ([]Passage, error) {
	ref := "project/" + q.Project
	text := strings.TrimSpace(q.Text)
	switch {
	case text == "":
		return nil, resource.Reject(ref, resource.ReasonInvalid, "query", "a query is required")
	case len(text) > MaxQueryLength:
		return nil, resource.Reject(ref, resource.ReasonInvalid, "query", "at most %d bytes", MaxQueryLength)
	case q.Limit < 0 || q.Limit > MaxLimit:
		return nil, resource.Reject(ref, resource.ReasonInvalid, "limit", "between 1 and %d", MaxLimit)
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	sources, err := s.readable(ctx, actor, q.Project, q.TaskPolicy, q.OnDemand)
	if err != nil {
		return nil, err
	}
	byID := map[[16]byte]readable{}
	var ids []pgtype.UUID
	for _, r := range sources {
		if r.reason != "" || (len(q.Sources) > 0 && !slices.Contains(q.Sources, r.src.Name)) {
			continue
		}
		byID[r.src.ID.Bytes] = r
		ids = append(ids, r.src.ID)
	}
	for _, name := range q.Sources {
		if !slices.ContainsFunc(sources, func(r readable) bool { return r.src.Name == name && r.reason == "" }) {
			return nil, resource.Reject(ref, resource.ReasonInvalid, "sources", "project %s may not read knowledge source %q (see `bloomery knowledge list --project %s`)", q.Project, name, q.Project)
		}
	}
	if len(ids) == 0 {
		return []Passage{}, nil
	}
	rows, err := s.store.Queries().SearchKnowledge(ctx, db.SearchKnowledgeParams{SourceIds: ids, Query: text, MaxResults: int32(limit)}) //nolint:gosec // limit ≤ MaxLimit
	if err != nil {
		return nil, fmt.Errorf("search knowledge: %w", err)
	}
	out := make([]Passage, len(rows))
	for i, r := range rows {
		src := byID[r.SourceID.Bytes].src
		out[i] = Passage{Source: src.Name, Scope: src.Scope, DocID: r.DocID, Title: r.Title, URI: r.Uri, Version: r.Version,
			Digest: r.Digest, Heading: r.Heading, Text: r.Body, Score: r.Score}
	}
	return out, nil
}

// DocumentQuery reads one document of a source on demand.
type DocumentQuery struct {
	Project    string
	Source     string
	DocID      string
	TaskPolicy map[string]any
}

// Document returns a document's chunks in order, as passages, if the
// project may read its source; truncated is true past MaxDocumentChunks.
// It is an on-demand read: knowledge.requirePinned refuses it.
func (s *Service) Document(ctx context.Context, actor string, q DocumentQuery) ([]Passage, bool, error) {
	ref := "project/" + q.Project
	if q.Source == "" || q.DocID == "" {
		return nil, false, resource.Reject(ref, resource.ReasonInvalid, "document", "a source and a document id are required")
	}
	sources, err := s.readable(ctx, actor, q.Project, q.TaskPolicy, true)
	if err != nil {
		return nil, false, err
	}
	i := slices.IndexFunc(sources, func(r readable) bool { return r.src.Name == q.Source && r.reason == "" })
	if i < 0 {
		return nil, false, resource.Reject(ref, resource.ReasonInvalid, "source", "project %s may not read knowledge source %q", q.Project, q.Source)
	}
	src := sources[i].src
	rows, err := s.store.Queries().GetKnowledgeDocumentChunks(ctx, db.GetKnowledgeDocumentChunksParams{
		SourceID: src.ID, DocID: q.DocID, MaxChunks: MaxDocumentChunks + 1})
	if err != nil {
		return nil, false, fmt.Errorf("read knowledge document: %w", err)
	}
	if len(rows) == 0 {
		return nil, false, fmt.Errorf("document %q of knowledge source %s: %w", q.DocID, q.Source, resource.ErrNotFound)
	}
	truncated := len(rows) > MaxDocumentChunks
	rows = rows[:min(len(rows), MaxDocumentChunks)]
	out := make([]Passage, len(rows))
	for i, r := range rows {
		out[i] = Passage{Source: src.Name, Scope: src.Scope, DocID: q.DocID, Title: r.Title, URI: r.Uri, Version: r.Version,
			Digest: r.Digest, Heading: r.Heading, Text: r.Body}
	}
	return out, truncated, nil
}

// readable is a visible source and, when the project may not read it,
// why not.
type readable struct {
	src    resource.KnowledgeSource
	reason string
}

// readable lists the sources visible from project with the project's
// policy, then taskPolicy when set, applied, after checking that actor may
// start runs there.
func (s *Service) readable(ctx context.Context, actor, project string, taskPolicy map[string]any, onDemand bool) ([]readable, error) {
	ref := "project/" + project
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionRunStart, authz.Target{Kind: "Run", Scope: ref})
	if err != nil {
		return nil, fmt.Errorf("authorize %s: %w", authz.ActionRunStart, err)
	}
	if !d.Allowed {
		return nil, resource.Reject(ref, resource.ReasonForbidden, "", "%s may not read knowledge for %s: %s", actor, project, d.Reason)
	}
	srcs, err := s.resources.KnowledgeSources(ctx, project)
	if err != nil {
		return nil, err
	}
	eff, err := s.resources.ExplainPolicy(ctx, project, "", "", "")
	if err != nil {
		return nil, err
	}
	if onDemand && (eff.Values[policyRequirePinned] == true || taskPolicy[policyRequirePinned] == true) {
		return nil, resource.Reject(ref, resource.ReasonForbidden, "", "policy %s forbids searching knowledge on demand in %s", policyRequirePinned, project)
	}
	out := make([]readable, len(srcs))
	for i, src := range srcs {
		r := readable{src: src, reason: denied(src, eff.Values, "")}
		if r.reason == "" && taskPolicy != nil {
			r.reason = denied(src, taskPolicy, "the task's ")
		}
		out[i] = r
	}
	return out, nil
}

// denied says why policy values keep a project from reading src, or "".
func denied(src resource.KnowledgeSource, values map[string]any, whose string) string {
	allowed, limitSources := stringList(values[policyAllowedSources])
	maxClass, limitClass := values[policyMaxClassification].(string)
	switch class := src.Spec.ClassificationOf(); {
	case limitSources && !slices.Contains(allowed, src.Name):
		return "not in " + whose + "policy " + policyAllowedSources
	case limitClass && slices.Index(api.Classifications, class) > slices.Index(api.Classifications, maxClass):
		return fmt.Sprintf("classified %s, above %spolicy %s %s", class, whose, policyMaxClassification, maxClass)
	}
	return ""
}

// stringList reads a policy list: []string from the merge, []any from a
// decoded JobSpec.
func stringList(v any) ([]string, bool) {
	switch t := v.(type) {
	case []string:
		return t, true
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

// SourceStatus is a visible source with its sync state.
type SourceStatus struct {
	Source resource.KnowledgeSource
	// Denied says why the project may not read it; empty when it may.
	Denied     string
	Documents  int
	LastSynced time.Time // zero before the first sync
	NextSync   time.Time
	LastError  string
}

// ListSources lists the sources visible from project and their state.
func (s *Service) ListSources(ctx context.Context, actor, project string) ([]SourceStatus, error) {
	srcs, err := s.readable(ctx, actor, project, nil, false)
	if err != nil {
		return nil, err
	}
	ids := make([]pgtype.UUID, len(srcs))
	for i, r := range srcs {
		ids[i] = r.src.ID
	}
	syncs, err := s.store.Queries().ListKnowledgeSyncs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list knowledge syncs: %w", err)
	}
	out := make([]SourceStatus, len(srcs))
	for i, r := range srcs {
		st := SourceStatus{Source: r.src, Denied: r.reason}
		if k := slices.IndexFunc(syncs, func(k db.KnowledgeSync) bool { return k.SourceID == r.src.ID }); k >= 0 {
			ks := syncs[k]
			st.Documents, st.NextSync, st.LastError = int(ks.Documents), ks.NextSyncAt.Time, ks.LastError
			if ks.LastSyncedAt.Valid {
				st.LastSynced = ks.LastSyncedAt.Time
			}
		}
		out[i] = st
	}
	return out, nil
}

// Audit action and event of a sync request.
const (
	AuditActionSyncRequest = "knowledge.sync.request"
	EventSyncRequested     = "dev.bloomery.knowledge.sync.requested"
)

// RequestSync makes a source due now. The actor must be allowed to apply
// resources at its scope.
func (s *Service) RequestSync(ctx context.Context, actor, scope, name string) error {
	ref := api.KindKnowledgeSource + " " + scope + "/" + name
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionResourceApply,
		authz.Target{Kind: api.KindKnowledgeSource, Scope: scope, Name: name})
	if err != nil {
		return fmt.Errorf("authorize %s: %w", authz.ActionResourceApply, err)
	}
	if !d.Allowed {
		return resource.Reject(ref, resource.ReasonForbidden, "", "%s may not sync %s: %s", actor, ref, d.Reason)
	}
	st, err := s.resources.Get(ctx, api.KindKnowledgeSource, scope, name)
	if err != nil {
		return err
	}
	var id pgtype.UUID
	if err := id.Scan(st.ID); err != nil {
		return fmt.Errorf("source id: %w", err)
	}
	now := s.now()
	return s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.EnsureKnowledgeSyncs(ctx, ts(now)); err != nil {
			return fmt.Errorf("ensure knowledge syncs: %w", err)
		}
		n, err := q.RequestKnowledgeSync(ctx, db.RequestKnowledgeSyncParams{SourceID: id, Now: ts(now)})
		if err != nil {
			return fmt.Errorf("request knowledge sync: %w", err)
		}
		if n == 0 {
			return fmt.Errorf("%s: %w", ref, resource.ErrNotFound)
		}
		return record(ctx, q, actor, AuditActionSyncRequest, EventSyncRequested, ref, map[string]any{"scope": scope, "name": name}, now)
	})
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// record writes an audit entry and an outbox event in q's transaction.
func record(ctx context.Context, q *db.Queries, actor, action, eventType, target string, data map[string]any, now time.Time) error {
	org, err := q.GetLiveOrganization(ctx)
	if err != nil {
		return fmt.Errorf("load organization for audit: %w", err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: actor, Action: action, Target: target, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: target, Data: data, Time: now})
}

var errLostLease = errors.New("knowledge: the sync lease expired before the result was written")
