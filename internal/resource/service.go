package resource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gowebpki/jcs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// Audit actions written by the service.
const (
	AuditActionApply  = "resource.apply"
	AuditActionDelete = "resource.delete"
)

// Options configures a Service.
type Options struct {
	Authorizer authz.Authorizer // default: authz.AllowAll
	Policy     *policy.Registry // default: policy.DefaultRegistry()
	Hooks      []AdmissionHook
	Now        func() time.Time // default: time.Now
}

// Service is the resource store with its admission pipeline (DESIGN §6.2).
type Service struct {
	store  *store.Store
	authz  authz.Authorizer
	policy *policy.Registry
	hooks  []AdmissionHook
	now    func() time.Time
}

// NewService returns a Service over st.
func NewService(st *store.Store, opts Options) *Service {
	s := &Service{store: st, authz: opts.Authorizer, policy: opts.Policy, hooks: opts.Hooks, now: opts.Now}
	if s.authz == nil {
		s.authz = authz.AllowAll{}
	}
	if s.policy == nil {
		s.policy = policy.DefaultRegistry()
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Policy returns the policy field registry used for admission.
func (s *Service) Policy() *policy.Registry { return s.policy }

// Stored is a resource as persisted.
type Stored struct {
	Object     api.Object
	ID         string
	Generation int64
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Operation says what an apply did.
type Operation string

// Apply outcomes.
const (
	OperationCreated   Operation = "created"
	OperationUpdated   Operation = "updated"
	OperationUnchanged Operation = "unchanged"
)

// ApplyResult is the outcome of Apply.
type ApplyResult struct {
	Stored    Stored
	Operation Operation
	DryRun    bool
}

var errDryRun = errors.New("dry run: roll back")

// Apply validates obj through the admission pipeline and upserts it. An
// unchanged spec and labels is a no-op; re-applying a deleted resource
// revives it with the next generation. Apply is idempotent.
func (s *Service) Apply(ctx context.Context, actor string, obj api.Object, dryRun bool) (ApplyResult, error) {
	obj, err := revalidate(obj)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := s.authorize(ctx, actor, authz.ActionResourceApply, obj.Ref(),
		authz.Target{Kind: obj.Kind, Scope: obj.Metadata.Scope, Name: obj.Metadata.Name}); err != nil {
		return ApplyResult{}, err
	}
	spec, labels, err := canonical(obj)
	if err != nil {
		return ApplyResult{}, err
	}
	var res ApplyResult
	err = s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockResourceWrites(ctx); err != nil {
			return fmt.Errorf("lock resources: %w", err)
		}
		cur, err := q.GetResourceAny(ctx, db.GetResourceAnyParams{Kind: obj.Kind, Scope: obj.Metadata.Scope, Name: obj.Metadata.Name})
		exists := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("load %s: %w", obj.Ref(), err)
		}
		if exists && !cur.DeletedAt.Valid && sameContent(cur, spec, labels) {
			res = ApplyResult{Stored: toStored(cur), Operation: OperationUnchanged}
			return nil
		}
		if err := s.admit(ctx, q, actor, obj); err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		ts := pgtype.Timestamptz{Time: now, Valid: true}
		var row db.Resource
		op := OperationCreated
		if exists {
			op = OperationUpdated
			row, err = q.UpdateResource(ctx, db.UpdateResourceParams{ID: cur.ID, Spec: spec, Labels: labels, UpdatedAt: ts})
		} else {
			row, err = q.InsertResource(ctx, db.InsertResourceParams{
				Kind: obj.Kind, Scope: obj.Metadata.Scope, Name: obj.Metadata.Name, Spec: spec, Labels: labels, CreatedAt: ts,
			})
		}
		if err != nil {
			return fmt.Errorf("write %s: %w", obj.Ref(), err)
		}
		if err := q.InsertRevision(ctx, db.InsertRevisionParams{
			ResourceID: row.ID, Generation: row.Generation, Spec: spec, Labels: labels, CreatedBy: actor, CreatedAt: ts,
		}); err != nil {
			return fmt.Errorf("write revision of %s: %w", obj.Ref(), err)
		}
		if err := s.record(ctx, q, row, actor, AuditActionApply, outbox.TypeResourceApplied, now, string(op)); err != nil {
			return err
		}
		res = ApplyResult{Stored: toStored(row), Operation: op}
		if dryRun {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		res.DryRun = true
		return res, nil
	}
	if err != nil {
		return ApplyResult{}, err
	}
	res.DryRun = dryRun
	return res, nil
}

// Delete soft-deletes a resource. Organizations, units and projects that
// still contain live resources cannot be deleted.
func (s *Service) Delete(ctx context.Context, actor, kind, scope, name string) (Stored, error) {
	ref := api.Object{Kind: kind, Metadata: api.Metadata{Scope: scope, Name: name}}.Ref()
	if err := s.authorize(ctx, actor, authz.ActionResourceDelete, ref, authz.Target{Kind: kind, Scope: scope, Name: name}); err != nil {
		return Stored{}, err
	}
	var out Stored
	err := s.store.InTx(ctx, func(q *db.Queries) error {
		if err := q.LockResourceWrites(ctx); err != nil {
			return fmt.Errorf("lock resources: %w", err)
		}
		cur, err := q.GetResource(ctx, db.GetResourceParams{Kind: kind, Scope: scope, Name: name})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: %w", ref, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("load %s: %w", ref, err)
		}
		if err := checkNoChildren(ctx, q, cur, ref); err != nil {
			return err
		}
		now := s.now().UTC().Truncate(time.Microsecond)
		row, err := q.SoftDeleteResource(ctx, db.SoftDeleteResourceParams{ID: cur.ID, DeletedAt: pgtype.Timestamptz{Time: now, Valid: true}})
		if err != nil {
			return fmt.Errorf("delete %s: %w", ref, err)
		}
		if err := s.record(ctx, q, row, actor, AuditActionDelete, outbox.TypeResourceDeleted, now, "deleted"); err != nil {
			return err
		}
		out = toStored(row)
		return nil
	})
	return out, err
}

func checkNoChildren(ctx context.Context, q *db.Queries, cur db.Resource, ref string) error {
	var n int64
	var err error
	switch cur.Kind {
	case api.KindOrganization:
		n, err = q.CountLiveExceptKind(ctx, api.KindOrganization)
	case api.KindUnit:
		scope, perr := api.ParseScope(cur.Scope)
		if perr != nil {
			return perr
		}
		n, err = q.CountLiveInScope(ctx, api.UnitScope(scope.ChildUnitPath(cur.Name)).String())
	case api.KindProject:
		n, err = q.CountLiveInScope(ctx, api.Scope{Type: api.ScopeProject, Project: cur.Name}.String())
	default:
		return nil
	}
	if err != nil {
		return fmt.Errorf("count children of %s: %w", ref, err)
	}
	if n > 0 {
		return reject(ref, ReasonConflict, "", "still contains %d live resource(s); delete them first", n)
	}
	return nil
}

// record writes the audit entry and outbox event of a change.
func (s *Service) record(ctx context.Context, q *db.Queries, row db.Resource, actor, action, eventType string, now time.Time, op string) error {
	orgID := row.ID
	if row.Kind != api.KindOrganization {
		org, err := q.GetLiveOrganization(ctx)
		if err != nil {
			return fmt.Errorf("load organization for audit: %w", err)
		}
		orgID = org.ID
	}
	ref := toObject(row).Ref()
	data := map[string]any{
		"kind": row.Kind, "scope": row.Scope, "name": row.Name,
		"generation": row.Generation, "operation": op,
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode audit data: %w", err)
	}
	if _, err := audit.Append(ctx, q, audit.Entry{OrgID: orgID, Time: now, Actor: actor, Action: action, Target: ref, Data: raw}); err != nil {
		return err
	}
	data["actor"] = actor
	return outbox.Enqueue(ctx, q, outbox.Event{Type: eventType, Subject: ref, Data: data, Time: now})
}

// AuthorizeApply checks that actor may apply obj, for work the API does
// before Apply (fetching a Skill's source, ADR 0076); Apply checks again.
func (s *Service) AuthorizeApply(ctx context.Context, actor string, obj api.Object) error {
	return s.authorize(ctx, actor, authz.ActionResourceApply, obj.Ref(),
		authz.Target{Kind: obj.Kind, Scope: obj.Metadata.Scope, Name: obj.Metadata.Name})
}

func (s *Service) authorize(ctx context.Context, actor string, action authz.Action, ref string, target authz.Target) error {
	d, err := s.authz.Authorize(ctx, authz.Subject{ID: actor}, action, target)
	if err != nil {
		return fmt.Errorf("authorize %s on %s: %w", action, ref, err)
	}
	if !d.Allowed {
		return reject(ref, ReasonForbidden, "", "%s is not allowed to %s: %s", actor, action, d.Reason)
	}
	return nil
}

// Get returns a live resource.
func (s *Service) Get(ctx context.Context, kind, scope, name string) (Stored, error) {
	row, err := s.store.Queries().GetResource(ctx, db.GetResourceParams{Kind: kind, Scope: scope, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, fmt.Errorf("%s %s/%s: %w", kind, scope, name, ErrNotFound)
	}
	if err != nil {
		return Stored{}, fmt.Errorf("get %s %s/%s: %w", kind, scope, name, err)
	}
	return toStored(row), nil
}

// ListQuery filters List. Empty fields match everything.
type ListQuery struct {
	Kind  string
	Scope string
	// After is the (kind, scope, name) of the last item of the previous page.
	After    [3]string
	PageSize int
}

// MaxPageSize bounds a List page.
const MaxPageSize = 500

// List returns live resources ordered by kind, scope, name. more is true when
// another page may follow.
func (s *Service) List(ctx context.Context, lq ListQuery) (items []Stored, more bool, err error) {
	size := lq.PageSize
	if size <= 0 || size > MaxPageSize {
		size = MaxPageSize
	}
	rows, err := s.store.Queries().ListResources(ctx, db.ListResourcesParams{
		Kind: lq.Kind, Scope: lq.Scope,
		AfterKind: lq.After[0], AfterScope: lq.After[1], AfterName: lq.After[2],
		PageSize: int32(size + 1), //nolint:gosec // size ≤ MaxPageSize
	})
	if err != nil {
		return nil, false, fmt.Errorf("list resources: %w", err)
	}
	if len(rows) > size {
		rows, more = rows[:size], true
	}
	items = make([]Stored, len(rows))
	for i, r := range rows {
		items[i] = toStored(r)
	}
	return items, more, nil
}

// Revision is one immutable version of a resource's spec.
type Revision struct {
	Generation int64
	Spec       json.RawMessage
	Labels     map[string]string
	CreatedBy  string
	CreatedAt  time.Time
}

// ListRevisions returns a live resource's revisions, newest first.
func (s *Service) ListRevisions(ctx context.Context, kind, scope, name string) ([]Revision, error) {
	cur, err := s.Get(ctx, kind, scope, name)
	if err != nil {
		return nil, err
	}
	var id pgtype.UUID
	if err := id.Scan(cur.ID); err != nil {
		return nil, fmt.Errorf("parse id: %w", err)
	}
	rows, err := s.store.Queries().ListRevisions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list revisions: %w", err)
	}
	out := make([]Revision, len(rows))
	for i, r := range rows {
		out[i] = Revision{Generation: r.Generation, Spec: r.Spec, Labels: decodeLabels(r.Labels), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt.Time}
	}
	return out, nil
}

// ExplainPolicy computes the effective policy for a project, optionally
// narrowed to a workflow and one of its nodes (DESIGN §10.3), for runs
// from source (ADR 0041; empty adds no source layers).
func (s *Service) ExplainPolicy(ctx context.Context, project, workflow, node, source string) (policy.Effective, error) {
	if node != "" && workflow == "" {
		return policy.Effective{}, reject("policy explain", ReasonInvalid, "node", "a node needs a workflow")
	}
	l := &loader{q: s.store.Queries()}
	pspec, err := l.projectSpec(ctx, project)
	if err != nil {
		return policy.Effective{}, err
	}
	if source != "" && !slices.Contains(api.RunSources, source) {
		return policy.Effective{}, reject("policy explain", ReasonInvalid, "source", "must be one of %v", api.RunSources)
	}
	layers, err := l.projectLayers(ctx, project)
	if err != nil {
		return policy.Effective{}, err
	}
	src, err := l.projectSourceLayers(ctx, project, source)
	if err != nil {
		return policy.Effective{}, err
	}
	if workflow == "" {
		layers = append(layers, src...)
	} else {
		wf, err := l.projectWorkflow(ctx, project, pspec, workflow)
		if err != nil {
			return policy.Effective{}, err
		}
		if wf == nil {
			return policy.Effective{}, fmt.Errorf("workflow %s in project %s: %w", workflow, project, ErrNotFound)
		}
		layers = workflowLayers(layers, workflow, wf.Spec, src)
		if node != "" {
			n, ok := wf.Spec.Nodes[node]
			if !ok {
				return policy.Effective{}, fmt.Errorf("node %s in workflow %s: %w", node, workflow, ErrNotFound)
			}
			layers = append(layers, ownPolicyLayers(node, n)...)
		}
	}
	return s.policy.Merge(layers)
}

// AuditVerify recomputes the organization's audit hash chain.
func (s *Service) AuditVerify(ctx context.Context) (audit.VerifyResult, error) {
	org, err := s.store.Queries().GetLiveOrganization(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return audit.VerifyResult{}, fmt.Errorf("organization: %w", ErrNotFound)
	}
	if err != nil {
		return audit.VerifyResult{}, fmt.Errorf("load organization: %w", err)
	}
	return audit.Verify(ctx, s.store.Queries(), org.ID)
}

// revalidate runs the schema and scope checks on obj (admission step 1),
// whatever produced it.
func revalidate(obj api.Object) (api.Object, error) {
	raw, err := json.Marshal(obj)
	if err != nil {
		return api.Object{}, fmt.Errorf("encode %s: %w", obj.Ref(), err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return api.Object{}, fmt.Errorf("decode %s: %w", obj.Ref(), err)
	}
	out, err := api.Parse(doc)
	if err != nil {
		var ve *api.ValidationError
		if errors.As(err, &ve) {
			problems := make([]Problem, len(ve.Causes))
			for i, c := range ve.Causes {
				problems[i] = Problem{Path: "schema", Message: c}
			}
			return api.Object{}, &AdmissionError{Ref: obj.Ref(), Reason: ReasonInvalid, Problems: problems}
		}
		return api.Object{}, &AdmissionError{Ref: obj.Ref(), Reason: ReasonInvalid, Problems: []Problem{{Path: "", Message: err.Error()}}}
	}
	return out, nil
}

// canonical returns the JCS form of the spec and labels, so equal content
// compares equal regardless of key order or whitespace.
func canonical(obj api.Object) (spec, labels []byte, err error) {
	spec, err = jcs.Transform(obj.Spec)
	if err != nil {
		return nil, nil, fmt.Errorf("canonicalize spec of %s: %w", obj.Ref(), err)
	}
	l := obj.Metadata.Labels
	if l == nil {
		l = map[string]string{}
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return nil, nil, fmt.Errorf("encode labels of %s: %w", obj.Ref(), err)
	}
	labels, err = jcs.Transform(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("canonicalize labels of %s: %w", obj.Ref(), err)
	}
	return spec, labels, nil
}

func sameContent(cur db.Resource, spec, labels []byte) bool {
	cs, err1 := jcs.Transform(cur.Spec)
	cl, err2 := jcs.Transform(cur.Labels)
	return err1 == nil && err2 == nil && bytes.Equal(cs, spec) && bytes.Equal(cl, labels)
}

func toObject(r db.Resource) api.Object {
	return api.Object{
		APIVersion: api.APIVersion,
		Kind:       r.Kind,
		Metadata:   api.Metadata{Name: r.Name, Scope: r.Scope, Labels: decodeLabels(r.Labels)},
		Spec:       json.RawMessage(r.Spec),
	}
}

func toStored(r db.Resource) Stored {
	return Stored{
		Object:     toObject(r),
		ID:         audit.UUIDString(r.ID),
		Generation: r.Generation,
		CreatedAt:  r.CreatedAt.Time,
		UpdatedAt:  r.UpdatedAt.Time,
	}
}

func decodeLabels(raw []byte) map[string]string {
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil || len(m) == 0 {
		return nil
	}
	return m
}
