package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/checkrules"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/skills"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
	"github.com/duongbinh2k1/bloomery/pkg/skill"
)

// ResourceHandler implements bloomery.v1.ResourceService and the audit part
// of AdminService (see AdminHandler).
type ResourceHandler struct {
	svc     *resource.Service
	skills  *skills.Store
	sources *skills.Fetcher
	rules   *checkrules.Store
	log     *slog.Logger
}

var _ bloomeryv1connect.ResourceServiceHandler = (*ResourceHandler)(nil)

// NewResourceHandler returns the resource and admin API over svc.
func NewResourceHandler(svc *resource.Service, log *slog.Logger) *ResourceHandler {
	return &ResourceHandler{svc: svc, log: log}
}

// WithSkills enables PushSkillBundle over st.
func (h *ResourceHandler) WithSkills(st *skills.Store) *ResourceHandler {
	h.skills = st
	return h
}

// WithCheckRules enables PushCheckRules over st.
func (h *ResourceHandler) WithCheckRules(st *checkrules.Store) *ResourceHandler {
	h.rules = st
	return h
}

// PushCheckRules implements ResourceService.PushCheckRules. The push itself
// changes nothing a run sees; applying a Pack that pins the digest does,
// and that goes through admission and the audit log (ADR 0050).
func (h *ResourceHandler) PushCheckRules(ctx context.Context, req *connect.Request[bloomeryv1.PushCheckRulesRequest]) (*connect.Response[bloomeryv1.PushCheckRulesResponse], error) {
	if h.rules == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("this server stores no check rules"))
	}
	if len(req.Msg.GetBundle()) == 0 {
		return nil, invalidArgument("bundle", "is required")
	}
	b, err := h.rules.Put(ctx, req.Msg.GetBundle())
	if err != nil {
		return nil, invalidArgument("bundle", err.Error())
	}
	h.log.InfoContext(ctx, "check rules stored", "digest", b.Digest, "files", len(b.Files), "by", actor(ctx))
	return connect.NewResponse(&bloomeryv1.PushCheckRulesResponse{Digest: b.Digest, Files: int32(len(b.Files))}), nil //nolint:gosec // ≤ bundle.MaxFiles
}

// PushSkillBundle implements ResourceService.PushSkillBundle.
func (h *ResourceHandler) PushSkillBundle(ctx context.Context, req *connect.Request[bloomeryv1.PushSkillBundleRequest]) (*connect.Response[bloomeryv1.PushSkillBundleResponse], error) {
	if h.skills == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("this server stores no skill bundles"))
	}
	if len(req.Msg.GetBundle()) == 0 {
		return nil, invalidArgument("bundle", "is required")
	}
	b, err := h.skills.Put(ctx, req.Msg.GetBundle())
	if err != nil {
		return nil, invalidArgument("bundle", err.Error())
	}
	tier, err := h.svc.RecordSkillBundle(ctx, actor(ctx), b)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	h.log.InfoContext(ctx, "skill bundle stored", "skill", b.Manifest.Name, "digest", b.Digest, "risk_tier", tier, "by", actor(ctx))
	return connect.NewResponse(&bloomeryv1.PushSkillBundleResponse{Digest: b.Digest, Name: b.Manifest.Name,
		Description: b.Manifest.Description, RiskTier: int32(tier)}), nil //nolint:gosec // 0..2
}

// ApproveSkill implements ResourceService.ApproveSkill.
func (h *ResourceHandler) ApproveSkill(ctx context.Context, req *connect.Request[bloomeryv1.ApproveSkillRequest]) (*connect.Response[bloomeryv1.ApproveSkillResponse], error) {
	if req.Msg.GetScope() == "" || req.Msg.GetName() == "" {
		return nil, invalidArgument("scope", "scope and name are required")
	}
	r, err := h.svc.ApproveSkill(ctx, actor(ctx), req.Msg.GetScope(), req.Msg.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.ApproveSkillResponse{Skill: skillReviewProto(r)}), nil
}

// Limits on the bundle text GetSkillBundle returns.
const (
	maxSkillFileText  = 64 << 10
	maxSkillTotalText = 1 << 20
)

// GetSkillBundle implements ResourceService.GetSkillBundle.
func (h *ResourceHandler) GetSkillBundle(ctx context.Context, req *connect.Request[bloomeryv1.GetSkillBundleRequest]) (*connect.Response[bloomeryv1.GetSkillBundleResponse], error) {
	if h.skills == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("this server stores no skill bundles"))
	}
	if req.Msg.GetScope() == "" || req.Msg.GetName() == "" {
		return nil, invalidArgument("scope", "scope and name are required")
	}
	st, err := h.svc.Get(ctx, api.KindSkill, req.Msg.GetScope(), req.Msg.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	spec, err := api.DecodeSpec[api.SkillSpec](st.Object)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	b, err := h.skills.Get(ctx, spec.Digest)
	if errors.Is(err, skills.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("bundle %s was not pushed to this server", spec.Digest))
	}
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.GetSkillBundleResponse{Digest: b.Digest, Files: skillFiles(b.Files)}), nil
}

// skillFiles renders bundle files for reviewers, cutting text to the limits.
func skillFiles(files []skill.File) []*bloomeryv1.SkillFile {
	out := make([]*bloomeryv1.SkillFile, 0, len(files))
	budget := maxSkillTotalText
	for _, f := range files {
		p := &bloomeryv1.SkillFile{Path: f.Path, Mode: uint32(f.Mode.Perm()), Size: int64(len(f.Data)), RiskTier: int32(skill.FileRisk(f))} //nolint:gosec // 0..2
		if !utf8.Valid(f.Data) || bytes.IndexByte(f.Data, 0) >= 0 {
			p.Binary = true
			out = append(out, p)
			continue
		}
		text := f.Data
		if limit := min(maxSkillFileText, budget); len(text) > limit {
			text, p.Truncated = text[:limit], true
			for len(text) > 0 && !utf8.Valid(text) {
				text = text[:len(text)-1]
			}
		}
		budget -= len(text)
		p.Text = string(text)
		out = append(out, p)
	}
	return out
}

// ListSkills implements ResourceService.ListSkills.
func (h *ResourceHandler) ListSkills(ctx context.Context, req *connect.Request[bloomeryv1.ListSkillsRequest]) (*connect.Response[bloomeryv1.ListSkillsResponse], error) {
	rs, err := h.svc.SkillReviews(ctx, actor(ctx), req.Msg.GetScope())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out := &bloomeryv1.ListSkillsResponse{}
	for _, r := range rs {
		out.Skills = append(out.Skills, skillReviewProto(r))
	}
	return connect.NewResponse(out), nil
}

func skillReviewProto(r resource.SkillReview) *bloomeryv1.SkillReview {
	p := &bloomeryv1.SkillReview{Scope: r.Scope, Name: r.Name, Digest: r.Digest, Version: r.Version,
		RiskTier: int32(r.RiskTier), State: r.State, Author: r.Author, ApprovedBy: r.ApprovedBy, //nolint:gosec // -1..2
		Deprecated: r.Deprecated, Sunset: r.Sunset, Description: r.Description, Owners: r.Owners,
		PushedBy: r.PushedBy, Source: r.Origin, Files: int32(r.Files), SizeBytes: r.SizeBytes, CanApprove: r.CanApprove} //nolint:gosec // ≤ skill.MaxFiles
	if !r.ApprovedAt.IsZero() {
		p.ApprovedAt = timestamppb.New(r.ApprovedAt)
	}
	if !r.PushedAt.IsZero() {
		p.PushedAt = timestamppb.New(r.PushedAt)
	}
	return p
}

// ApproveMcpServer implements ResourceService.ApproveMcpServer.
func (h *ResourceHandler) ApproveMcpServer(ctx context.Context, req *connect.Request[bloomeryv1.ApproveMcpServerRequest]) (*connect.Response[bloomeryv1.ApproveMcpServerResponse], error) {
	if req.Msg.GetScope() == "" || req.Msg.GetName() == "" {
		return nil, invalidArgument("scope", "scope and name are required")
	}
	r, err := h.svc.ApproveMcpServer(ctx, actor(ctx), req.Msg.GetScope(), req.Msg.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.ApproveMcpServerResponse{Server: mcpServerReviewProto(r)}), nil
}

// ListMcpServers implements ResourceService.ListMcpServers.
func (h *ResourceHandler) ListMcpServers(ctx context.Context, req *connect.Request[bloomeryv1.ListMcpServersRequest]) (*connect.Response[bloomeryv1.ListMcpServersResponse], error) {
	rs, err := h.svc.McpServerReviews(ctx, actor(ctx), req.Msg.GetScope())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out := &bloomeryv1.ListMcpServersResponse{}
	for _, r := range rs {
		out.Servers = append(out.Servers, mcpServerReviewProto(r))
	}
	return connect.NewResponse(out), nil
}

func mcpServerReviewProto(r resource.McpServerReview) *bloomeryv1.McpServerReview {
	p := &bloomeryv1.McpServerReview{Scope: r.Scope, Name: r.Name, Digest: r.Digest, Transport: r.Spec.Transport,
		Url: r.Spec.URL, Command: r.Spec.Command, Tools: r.Tools, Description: r.Spec.Description, Owners: r.Spec.Owners,
		State: r.State, Author: r.Author, ApprovedBy: r.ApprovedBy, CanApprove: r.CanApprove}
	if !r.UpdatedAt.IsZero() {
		p.UpdatedAt = timestamppb.New(r.UpdatedAt)
	}
	if !r.ApprovedAt.IsZero() {
		p.ApprovedAt = timestamppb.New(r.ApprovedAt)
	}
	return p
}

// actor is the authenticated caller (authn middleware), or anonymous.
func actor(ctx context.Context) string { return authn.SubjectFrom(ctx).ID }

// Apply implements ResourceService.Apply.
func (h *ResourceHandler) Apply(ctx context.Context, req *connect.Request[bloomeryv1.ApplyRequest]) (*connect.Response[bloomeryv1.ApplyResponse], error) {
	if req.Msg.GetResource() == nil {
		return nil, invalidArgument("resource", "is required")
	}
	obj, err := fromProto(req.Msg.GetResource())
	if err != nil {
		return nil, invalidArgument("resource", err.Error())
	}
	if err := h.fetchSkillSource(ctx, obj); err != nil {
		return nil, err
	}
	res, err := h.svc.Apply(ctx, actor(ctx), obj, req.Msg.GetDryRun())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out, err := toProto(res.Stored)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	h.log.InfoContext(ctx, "resource applied", "ref", obj.Ref(), "operation", string(res.Operation), "dry_run", res.DryRun)
	return connect.NewResponse(&bloomeryv1.ApplyResponse{Resource: out, Operation: operationProto(res.Operation), DryRun: res.DryRun}), nil
}

// Get implements ResourceService.Get.
func (h *ResourceHandler) Get(ctx context.Context, req *connect.Request[bloomeryv1.GetRequest]) (*connect.Response[bloomeryv1.GetResponse], error) {
	m := req.Msg
	st, err := h.svc.Get(ctx, m.GetKind(), m.GetScope(), m.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out, err := toProto(st)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.GetResponse{Resource: out}), nil
}

// List implements ResourceService.List.
func (h *ResourceHandler) List(ctx context.Context, req *connect.Request[bloomeryv1.ListRequest]) (*connect.Response[bloomeryv1.ListResponse], error) {
	m := req.Msg
	after, err := decodePageToken(m.GetPageToken())
	if err != nil {
		return nil, invalidArgument("page_token", "is not a token returned by List")
	}
	items, more, err := h.svc.List(ctx, resource.ListQuery{Kind: m.GetKind(), Scope: m.GetScope(), After: after, PageSize: int(m.GetPageSize())})
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.ListResponse{Resources: make([]*bloomeryv1.Resource, 0, len(items))}
	for _, it := range items {
		out, err := toProto(it)
		if err != nil {
			return nil, toConnectError(ctx, h.log, err)
		}
		resp.Resources = append(resp.Resources, out)
	}
	if more && len(items) > 0 {
		last := items[len(items)-1].Object
		resp.NextPageToken = encodePageToken([3]string{last.Kind, last.Metadata.Scope, last.Metadata.Name})
	}
	return connect.NewResponse(resp), nil
}

// Delete implements ResourceService.Delete.
func (h *ResourceHandler) Delete(ctx context.Context, req *connect.Request[bloomeryv1.DeleteRequest]) (*connect.Response[bloomeryv1.DeleteResponse], error) {
	m := req.Msg
	st, err := h.svc.Delete(ctx, actor(ctx), m.GetKind(), m.GetScope(), m.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out, err := toProto(st)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	h.log.InfoContext(ctx, "resource deleted", "ref", st.Object.Ref())
	return connect.NewResponse(&bloomeryv1.DeleteResponse{Resource: out}), nil
}

// ListRevisions implements ResourceService.ListRevisions.
func (h *ResourceHandler) ListRevisions(ctx context.Context, req *connect.Request[bloomeryv1.ListRevisionsRequest]) (*connect.Response[bloomeryv1.ListRevisionsResponse], error) {
	m := req.Msg
	revs, err := h.svc.ListRevisions(ctx, m.GetKind(), m.GetScope(), m.GetName())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.ListRevisionsResponse{}
	for _, r := range revs {
		spec, err := jsonToStruct(r.Spec)
		if err != nil {
			return nil, toConnectError(ctx, h.log, err)
		}
		resp.Revisions = append(resp.Revisions, &bloomeryv1.Revision{
			Generation: r.Generation, Spec: spec, Labels: r.Labels,
			CreatedBy: r.CreatedBy, CreateTime: timestamppb.New(r.CreatedAt),
		})
	}
	return connect.NewResponse(resp), nil
}

// ExplainPolicy implements ResourceService.ExplainPolicy.
func (h *ResourceHandler) ExplainPolicy(ctx context.Context, req *connect.Request[bloomeryv1.ExplainPolicyRequest]) (*connect.Response[bloomeryv1.ExplainPolicyResponse], error) {
	m := req.Msg
	if m.GetProject() == "" {
		return nil, invalidArgument("project", "is required")
	}
	eff, err := h.svc.ExplainPolicy(ctx, m.GetProject(), m.GetWorkflow(), m.GetNode(), m.GetSource())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp, err := explainProto(eff)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(resp), nil
}

// ListWorkflows implements ResourceService.ListWorkflows.
func (h *ResourceHandler) ListWorkflows(ctx context.Context, req *connect.Request[bloomeryv1.ListWorkflowsRequest]) (*connect.Response[bloomeryv1.ListWorkflowsResponse], error) {
	project := req.Msg.GetProject()
	if project == "" {
		return nil, invalidArgument("project", "is required")
	}
	wfs, err := h.svc.ListWorkflows(ctx, project)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.ListWorkflowsResponse{Workflows: make([]*bloomeryv1.ProjectWorkflow, 0, len(wfs))}
	for _, w := range wfs {
		raw, err := json.Marshal(w.Spec)
		if err != nil {
			return nil, toConnectError(ctx, h.log, fmt.Errorf("encode workflow %s: %w", w.Name, err))
		}
		spec, err := jsonToStruct(raw)
		if err != nil {
			return nil, toConnectError(ctx, h.log, err)
		}
		resp.Workflows = append(resp.Workflows, &bloomeryv1.ProjectWorkflow{Name: w.Name, Source: w.Source, Spec: spec, Generation: w.Generation})
	}
	return connect.NewResponse(resp), nil
}

// ExportSchema implements ResourceService.ExportSchema.
func (h *ResourceHandler) ExportSchema(ctx context.Context, req *connect.Request[bloomeryv1.ExportSchemaRequest]) (*connect.Response[bloomeryv1.ExportSchemaResponse], error) {
	kinds := api.Kinds()
	if k := req.Msg.GetKind(); k != "" {
		if !api.IsKind(k) {
			return nil, invalidArgument("kind", fmt.Sprintf("unknown kind %q", k))
		}
		kinds = []string{k}
	}
	resp := &bloomeryv1.ExportSchemaResponse{}
	for _, k := range kinds {
		raw, err := api.Schema(k)
		if err != nil {
			return nil, toConnectError(ctx, h.log, err)
		}
		resp.Schemas = append(resp.Schemas, &bloomeryv1.KindSchema{Kind: k, SchemaJson: string(raw)})
	}
	return connect.NewResponse(resp), nil
}

// AuditVerify implements AdminService.AuditVerify.
func (h *ResourceHandler) AuditVerify(ctx context.Context, _ *connect.Request[bloomeryv1.AuditVerifyRequest]) (*connect.Response[bloomeryv1.AuditVerifyResponse], error) {
	res, err := h.svc.AuditVerify(ctx)
	resp := &bloomeryv1.AuditVerifyResponse{Ok: err == nil, Entries: res.Entries, LastId: res.LastID, LastHash: hex.EncodeToString(res.LastHash),
		Checkpoints: res.Checkpoints}
	var ce *audit.ChainError
	if errors.As(err, &ce) {
		h.log.WarnContext(ctx, "audit chain is broken", "broken_id", ce.ID, "reason", ce.Reason)
		resp.BrokenId, resp.BrokenReason = ce.ID, ce.Reason
		return connect.NewResponse(resp), nil
	}
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(resp), nil
}

func fromProto(r *bloomeryv1.Resource) (api.Object, error) {
	spec := []byte("{}")
	if r.GetSpec() != nil {
		var err error
		if spec, err = protojson.Marshal(r.GetSpec()); err != nil {
			return api.Object{}, fmt.Errorf("encode spec: %w", err)
		}
	}
	md := r.GetMetadata()
	return api.Object{
		APIVersion: r.GetApiVersion(),
		Kind:       r.GetKind(),
		Metadata:   api.Metadata{Name: md.GetName(), Scope: md.GetScope(), Labels: md.GetLabels()},
		Spec:       spec,
	}, nil
}

func toProto(st resource.Stored) (*bloomeryv1.Resource, error) {
	spec, err := jsonToStruct(st.Object.Spec)
	if err != nil {
		return nil, err
	}
	o := st.Object
	return &bloomeryv1.Resource{
		ApiVersion: o.APIVersion,
		Kind:       o.Kind,
		Metadata:   &bloomeryv1.Metadata{Name: o.Metadata.Name, Scope: o.Metadata.Scope, Labels: o.Metadata.Labels},
		Spec:       spec,
		Status: &bloomeryv1.ResourceStatus{
			Id: st.ID, Generation: st.Generation,
			CreateTime: timestamppb.New(st.CreatedAt), UpdateTime: timestamppb.New(st.UpdatedAt),
		},
	}, nil
}

func jsonToStruct(raw json.RawMessage) (*structpb.Struct, error) {
	s := &structpb.Struct{}
	if err := protojson.Unmarshal(raw, s); err != nil {
		return nil, fmt.Errorf("decode spec: %w", err)
	}
	return s, nil
}

func operationProto(op resource.Operation) bloomeryv1.ApplyResponse_Operation {
	switch op {
	case resource.OperationCreated:
		return bloomeryv1.ApplyResponse_OPERATION_CREATED
	case resource.OperationUpdated:
		return bloomeryv1.ApplyResponse_OPERATION_UPDATED
	case resource.OperationUnchanged:
		return bloomeryv1.ApplyResponse_OPERATION_UNCHANGED
	default:
		return bloomeryv1.ApplyResponse_OPERATION_UNSPECIFIED
	}
}

func explainProto(eff policy.Effective) (*bloomeryv1.ExplainPolicyResponse, error) {
	resp := &bloomeryv1.ExplainPolicyResponse{}
	fields := make([]string, 0, len(eff.Explain))
	for f := range eff.Explain {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	for _, f := range fields {
		e := eff.Explain[f]
		value, err := toValue(e.Value)
		if err != nil {
			return nil, err
		}
		pf := &bloomeryv1.PolicyField{Field: f, Value: value, ValueLayer: e.ValueLayer, MandatoryLayer: e.MandatoryLayer, Clamped: e.Clamped}
		if e.Mandatory != nil {
			if pf.Mandatory, err = toValue(e.Mandatory); err != nil {
				return nil, err
			}
		}
		resp.Fields = append(resp.Fields, pf)
	}
	for _, v := range eff.Violations {
		value, err := toValue(v.Value)
		if err != nil {
			return nil, err
		}
		limit, err := toValue(v.Limit)
		if err != nil {
			return nil, err
		}
		resp.Violations = append(resp.Violations, &bloomeryv1.PolicyViolation{
			Field: v.Field, Layer: v.Layer, Value: value, Limit: limit, LimitLayer: v.LimitLayer, Op: v.Op,
		})
	}
	return resp, nil
}

// toValue converts a normalized policy value (int64, float64, bool, string, []string).
func toValue(v any) (*structpb.Value, error) {
	switch t := v.(type) {
	case int64:
		return structpb.NewNumberValue(float64(t)), nil
	case []string:
		items := make([]any, len(t))
		for i, s := range t {
			items[i] = s
		}
		l, err := structpb.NewList(items)
		if err != nil {
			return nil, fmt.Errorf("encode policy value: %w", err)
		}
		return structpb.NewListValue(l), nil
	default:
		val, err := structpb.NewValue(t)
		if err != nil {
			return nil, fmt.Errorf("encode policy value: %w", err)
		}
		return val, nil
	}
}

func encodePageToken(after [3]string) string {
	raw, _ := json.Marshal(after) // a [3]string always encodes
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodePageToken(tok string) ([3]string, error) {
	var after [3]string
	if tok == "" {
		return after, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return after, err
	}
	err = json.Unmarshal(raw, &after)
	return after, err
}
