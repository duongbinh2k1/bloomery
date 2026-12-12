package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authn"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
	"github.com/duongbinh2k1/bloomery/internal/outbox/deliveries"
	"github.com/duongbinh2k1/bloomery/internal/runnerapi"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
)

// RunnerHandler implements bloomery.v1.RunnerService.
type RunnerHandler struct {
	svc *runnerapi.Service
	log *slog.Logger
}

var _ bloomeryv1connect.RunnerServiceHandler = (*RunnerHandler)(nil)

// NewRunnerHandler returns the runner protocol API over svc.
func NewRunnerHandler(svc *runnerapi.Service, log *slog.Logger) *RunnerHandler {
	return &RunnerHandler{svc: svc, log: log}
}

type runnerKey struct{}

// RunnerAuth authenticates RunnerService calls with the runner credential
// (Authorization: Bearer blr_…). Register is exempt: it carries a join
// token in its body.
func RunnerAuth(svc *runnerapi.Service, next http.Handler) http.Handler {
	register := "/" + bloomeryv1connect.RunnerServiceName + "/Register"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == register {
			next.ServeHTTP(w, r)
			return
		}
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		runner, err := svc.Authenticate(r.Context(), strings.TrimSpace(tok))
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="bloomery-runner"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthenticated","message":"missing or invalid runner credential"}`))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), runnerKey{}, runner)))
	})
}

func runnerFrom(ctx context.Context) runnerapi.Runner {
	r, _ := ctx.Value(runnerKey{}).(runnerapi.Runner)
	return r
}

// Register implements RunnerService.Register.
func (h *RunnerHandler) Register(ctx context.Context, req *connect.Request[bloomeryv1.RegisterRequest]) (*connect.Response[bloomeryv1.RegisterResponse], error) {
	m, c := req.Msg, req.Msg.GetCapabilities()
	out, err := h.svc.Register(ctx, runnerapi.RegisterInput{
		JoinToken: m.GetJoinToken(), Name: m.GetName(), PublicKey: m.GetPublicKey(), Labels: m.GetLabels(),
		Harnesses: c.GetHarnesses(), Provider: c.GetSandboxProvider(), Isolation: c.GetIsolation(),
		OS: c.GetOs(), Arch: c.GetArch(), Version: c.GetVersion(),
	})
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.RegisterResponse{RunnerId: out.RunnerID, Credential: out.Credential, Pool: out.Pool}), nil
}

// LeaseTask implements RunnerService.LeaseTask.
func (h *RunnerHandler) LeaseTask(ctx context.Context, req *connect.Request[bloomeryv1.LeaseTaskRequest]) (*connect.Response[bloomeryv1.LeaseTaskResponse], error) {
	l, err := h.svc.Lease(ctx, runnerFrom(ctx), time.Duration(req.Msg.GetWaitSeconds())*time.Second)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.LeaseTaskResponse{}
	if l != nil {
		resp.Lease = &bloomeryv1.Lease{
			TaskId: audit.UUIDString(l.Task.ID), LeaseId: l.LeaseID, Jobspec: l.JobSpec, JobspecDigest: l.JobSpecHash,
			LeaseExpiresAt: timestamppb.New(l.ExpiresAt), RunnerId: audit.UUIDString(runnerFrom(ctx).ID),
			Credentials:    leaseCredentials(l),
			ModelProviders: l.GatewayKey.Providers,
		}
		h.log.InfoContext(ctx, "task leased", "task_id", resp.Lease.TaskId, "runner_id", audit.UUIDString(runnerFrom(ctx).ID))
	}
	return connect.NewResponse(resp), nil
}

// leaseCredentials are the short-lived credentials a lease carries: the
// SCM token with the user name git sends it under, and the model key.
func leaseCredentials(l *runnerapi.Lease) *bloomeryv1.Credentials {
	c := &bloomeryv1.Credentials{ScmToken: l.SCMToken.Value}
	if l.SCMToken.Value != "" {
		c.ScmTokenUser = l.SCMToken.GitUsername()
	}
	if !l.SCMToken.ExpiresAt.IsZero() {
		c.ScmTokenExpiresAt = timestamppb.New(l.SCMToken.ExpiresAt)
	}
	if k := l.GatewayKey; k.Value != "" {
		c.GatewayUrl, c.GatewayKey = k.BaseURL, k.Value
		if !k.ExpiresAt.IsZero() {
			c.GatewayKeyExpiresAt = timestamppb.New(k.ExpiresAt)
		}
	}
	return c
}

// Heartbeat implements RunnerService.Heartbeat.
func (h *RunnerHandler) Heartbeat(ctx context.Context, req *connect.Request[bloomeryv1.HeartbeatRequest]) (*connect.Response[bloomeryv1.HeartbeatResponse], error) {
	exp, err := h.svc.Heartbeat(ctx, runnerFrom(ctx), req.Msg.GetTaskId(), req.Msg.GetLeaseId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.HeartbeatResponse{LeaseExpiresAt: timestamppb.New(exp)}), nil
}

// StreamLogs implements RunnerService.StreamLogs.
func (h *RunnerHandler) StreamLogs(ctx context.Context, req *connect.Request[bloomeryv1.StreamLogsRequest]) (*connect.Response[bloomeryv1.StreamLogsResponse], error) {
	chunks := make([]runnerapi.LogChunk, 0, len(req.Msg.GetChunks()))
	for _, c := range req.Msg.GetChunks() {
		chunks = append(chunks, runnerapi.LogChunk{Seq: c.GetSeq(), Stream: c.GetStream(), Data: c.GetData()})
	}
	truncated, err := h.svc.AppendLogs(ctx, runnerFrom(ctx), req.Msg.GetTaskId(), req.Msg.GetLeaseId(), chunks)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.StreamLogsResponse{Truncated: truncated}), nil
}

// UploadArtifact implements RunnerService.UploadArtifact.
func (h *RunnerHandler) UploadArtifact(ctx context.Context, req *connect.Request[bloomeryv1.UploadArtifactRequest]) (*connect.Response[bloomeryv1.UploadArtifactResponse], error) {
	m := req.Msg
	uri, err := h.svc.UploadArtifact(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetPath(), m.GetSha256(), m.GetContent())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.UploadArtifactResponse{Uri: uri}), nil
}

// FetchSkillBundle implements RunnerService.FetchSkillBundle.
func (h *RunnerHandler) FetchSkillBundle(ctx context.Context, req *connect.Request[bloomeryv1.FetchSkillBundleRequest]) (*connect.Response[bloomeryv1.FetchSkillBundleResponse], error) {
	m := req.Msg
	data, err := h.svc.FetchSkillBundle(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetDigest())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.FetchSkillBundleResponse{Bundle: data}), nil
}

// FetchCheckRules implements RunnerService.FetchCheckRules.
func (h *RunnerHandler) FetchCheckRules(ctx context.Context, req *connect.Request[bloomeryv1.FetchCheckRulesRequest]) (*connect.Response[bloomeryv1.FetchCheckRulesResponse], error) {
	m := req.Msg
	data, err := h.svc.FetchCheckRules(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetDigest())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.FetchCheckRulesResponse{Bundle: data}), nil
}

// FetchKnowledge implements RunnerService.FetchKnowledge.
func (h *RunnerHandler) FetchKnowledge(ctx context.Context, req *connect.Request[bloomeryv1.FetchKnowledgeRequest]) (*connect.Response[bloomeryv1.FetchKnowledgeResponse], error) {
	m := req.Msg
	results, err := h.svc.FetchKnowledge(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.FetchKnowledgeResponse{Results: make([]*bloomeryv1.KnowledgeResult, len(results))}
	for i, r := range results {
		resp.Results[i] = &bloomeryv1.KnowledgeResult{Query: r.Query, Passages: passagesPB(r.Passages), All: r.All,
			Sources: r.Sources, OmittedDocuments: int32(r.Omitted)} //nolint:gosec // at most pk.MaxDocuments per source
	}
	return connect.NewResponse(resp), nil
}

// SearchKnowledgeForTask implements RunnerService.SearchKnowledgeForTask.
func (h *RunnerHandler) SearchKnowledgeForTask(ctx context.Context, req *connect.Request[bloomeryv1.SearchKnowledgeForTaskRequest]) (*connect.Response[bloomeryv1.SearchKnowledgeForTaskResponse], error) {
	m := req.Msg
	ps, err := h.svc.SearchKnowledgeForTask(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetQuery(), m.GetSources(), int(m.GetLimit()))
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.SearchKnowledgeForTaskResponse{Passages: passagesPB(ps)}), nil
}

// GetKnowledgeDocument implements RunnerService.GetKnowledgeDocument.
func (h *RunnerHandler) GetKnowledgeDocument(ctx context.Context, req *connect.Request[bloomeryv1.GetKnowledgeDocumentRequest]) (*connect.Response[bloomeryv1.GetKnowledgeDocumentResponse], error) {
	m := req.Msg
	ps, truncated, err := h.svc.GetKnowledgeDocument(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetSource(), m.GetDocumentId())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.GetKnowledgeDocumentResponse{Passages: passagesPB(ps), Truncated: truncated}), nil
}

// CompleteTask implements RunnerService.CompleteTask.
func (h *RunnerHandler) CompleteTask(ctx context.Context, req *connect.Request[bloomeryv1.CompleteTaskRequest]) (*connect.Response[bloomeryv1.CompleteTaskResponse], error) {
	m, r := req.Msg, req.Msg.GetResult()
	res := runnerapi.Result{Attestation: m.GetAttestation(),
		Succeeded: r.GetSucceeded(), ErrorCode: r.GetErrorCode(), ErrorMessage: r.GetErrorMessage(),
		Commit: r.GetCommitSha(), Branch: r.GetBranch(), ReusedCommit: r.GetReusedCommit(),
		Usage:     runnerapi.Usage{InputTokens: r.GetUsage().GetInputTokens(), OutputTokens: r.GetUsage().GetOutputTokens(), CostUSD: r.GetUsage().GetCostUsd()},
		StartedAt: r.GetStartedAt().AsTime(), FinishedAt: r.GetFinishedAt().AsTime(),
	}
	if r.GetOutputs() != nil {
		res.Outputs = r.GetOutputs().AsMap()
	}
	for _, a := range r.GetArtifacts() {
		res.Artifacts = append(res.Artifacts, runnerapi.ArtifactRef{Name: a.GetName(), Path: a.GetPath(),
			SHA256: a.GetSha256(), Size: a.GetSize(), MediaType: a.GetMediaType()})
	}
	res.ProtectedChanges = r.GetProtectedChanges()
	if c := r.GetChanges(); c != nil {
		res.Changes = &evidence.Changes{Files: c.GetFiles(), FileCount: int(c.GetFileCount()), Added: c.GetAdded(),
			Deleted: c.GetDeleted(), Truncated: c.GetTruncated()}
		if res.Changes.Files == nil {
			res.Changes.Files = []string{}
		}
	}
	for _, l := range r.GetLessons() {
		res.Lessons = append(res.Lessons, knowledge.Proposal{Title: l.GetTitle(), Body: l.GetBody(), AppliesTo: l.GetAppliesTo()})
	}
	status, err := h.svc.Complete(ctx, runnerFrom(ctx), m.GetTaskId(), m.GetLeaseId(), m.GetIdempotencyKey(), m.GetJobspecDigest(), res)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	h.log.InfoContext(ctx, "task completed", "task_id", m.GetTaskId(), "status", status)
	return connect.NewResponse(&bloomeryv1.CompleteTaskResponse{Status: status}), nil
}

// AdminHandler implements bloomery.v1.AdminService.
type AdminHandler struct {
	*ResourceHandler
	runners    *runnerapi.Service
	deliveries *deliveries.Service
}

var _ bloomeryv1connect.AdminServiceHandler = (*AdminHandler)(nil)

// NewAdminHandler serves AdminService; runners may be nil (runner RPCs then
// fail as unimplemented).
func NewAdminHandler(res *ResourceHandler, runners *runnerapi.Service, dl *deliveries.Service) *AdminHandler {
	return &AdminHandler{ResourceHandler: res, runners: runners, deliveries: dl}
}

// ListDeliveries implements AdminService.ListDeliveries.
func (h *AdminHandler) ListDeliveries(ctx context.Context, req *connect.Request[bloomeryv1.ListDeliveriesRequest]) (*connect.Response[bloomeryv1.ListDeliveriesResponse], error) {
	if h.deliveries == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errNoDeliveries)
	}
	m := req.Msg
	rows, err := h.deliveries.List(ctx, authn.SubjectFrom(ctx).ID, deliveries.Filter{Status: m.GetStatus(), Sink: m.GetSink(),
		Before: m.GetBefore(), Max: int(m.GetPageSize())})
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.ListDeliveriesResponse{}
	for _, r := range rows {
		d := &bloomeryv1.Delivery{Id: r.ID, Sink: r.Sink, Status: r.Status, Attempts: r.Attempts, EventType: r.EventType,
			Subject: r.Subject, EventId: r.OutboxID, LastError: r.LastError.String, CreatedAt: timestamppb.New(r.CreatedAt.Time),
			NextAttemptAt: timestamppb.New(r.NextAttemptAt.Time)}
		if r.LastAttemptAt.Valid {
			d.LastAttemptAt = timestamppb.New(r.LastAttemptAt.Time)
		}
		if r.FinishedAt.Valid {
			d.FinishedAt = timestamppb.New(r.FinishedAt.Time)
		}
		resp.Deliveries = append(resp.Deliveries, d)
	}
	return connect.NewResponse(resp), nil
}

// Redeliver implements AdminService.Redeliver.
func (h *AdminHandler) Redeliver(ctx context.Context, req *connect.Request[bloomeryv1.RedeliverRequest]) (*connect.Response[bloomeryv1.RedeliverResponse], error) {
	if h.deliveries == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errNoDeliveries)
	}
	if _, err := h.deliveries.Redeliver(ctx, authn.SubjectFrom(ctx).ID, req.Msg.GetId()); err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.RedeliverResponse{}), nil
}

var errNoDeliveries = errors.New("event deliveries are not served by this server")

func (h *AdminHandler) runnersOrUnimplemented() error {
	if h.runners == nil {
		return connect.NewError(connect.CodeUnimplemented, errNoRunners)
	}
	return nil
}

// CreateJoinToken implements AdminService.CreateJoinToken.
func (h *AdminHandler) CreateJoinToken(ctx context.Context, req *connect.Request[bloomeryv1.CreateJoinTokenRequest]) (*connect.Response[bloomeryv1.CreateJoinTokenResponse], error) {
	if err := h.runnersOrUnimplemented(); err != nil {
		return nil, err
	}
	tok, exp, err := h.runners.CreateJoinToken(ctx, authn.SubjectFrom(ctx).ID, req.Msg.GetPool(), time.Duration(req.Msg.GetTtlSeconds())*time.Second)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.CreateJoinTokenResponse{Token: tok, ExpiresAt: timestamppb.New(exp)}), nil
}

// ListRunners implements AdminService.ListRunners.
func (h *AdminHandler) ListRunners(ctx context.Context, _ *connect.Request[bloomeryv1.ListRunnersRequest]) (*connect.Response[bloomeryv1.ListRunnersResponse], error) {
	if err := h.runnersOrUnimplemented(); err != nil {
		return nil, err
	}
	rows, err := h.runners.ListRunners(ctx, authn.SubjectFrom(ctx).ID)
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	resp := &bloomeryv1.ListRunnersResponse{}
	for _, r := range rows {
		resp.Runners = append(resp.Runners, &bloomeryv1.Runner{
			Id: audit.UUIDString(r.ID), Name: r.Name, Pool: r.Pool, KeyId: r.KeyID, Labels: r.Labels,
			Harnesses: r.Harnesses, Isolation: r.Isolation, CreatedAt: timestamppb.New(r.CreatedAt.Time),
			LastSeenAt: timestamppb.New(r.LastSeenAt.Time), Revoked: r.RevokedAt.Valid,
		})
	}
	return connect.NewResponse(resp), nil
}

// RevokeRunner implements AdminService.RevokeRunner.
func (h *AdminHandler) RevokeRunner(ctx context.Context, req *connect.Request[bloomeryv1.RevokeRunnerRequest]) (*connect.Response[bloomeryv1.RevokeRunnerResponse], error) {
	if err := h.runnersOrUnimplemented(); err != nil {
		return nil, err
	}
	if err := h.runners.RevokeRunner(ctx, authn.SubjectFrom(ctx).ID, req.Msg.GetRunnerId()); err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.RevokeRunnerResponse{}), nil
}
