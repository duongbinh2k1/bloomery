package api

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1/bloomeryv1connect"
	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/engine"
	"github.com/duongbinh2k1/bloomery/internal/runs"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// IdempotencyHeader carries the client's idempotency key (DESIGN §24).
const IdempotencyHeader = "Idempotency-Key"

// watchPoll is how often WatchRun checks for changes.
const watchPoll = 250 * time.Millisecond

// RunHandler serves RunService and InboxService.
type RunHandler struct {
	svc *runs.Service
	log *slog.Logger
}

var (
	_ bloomeryv1connect.RunServiceHandler   = (*RunHandler)(nil)
	_ bloomeryv1connect.InboxServiceHandler = (*RunHandler)(nil)
)

// NewRunHandler creates the handler.
func NewRunHandler(svc *runs.Service, log *slog.Logger) *RunHandler {
	return &RunHandler{svc: svc, log: log}
}

func (h *RunHandler) fail(ctx context.Context, err error) error {
	return toConnectError(ctx, h.log, err)
}

// StartRun implements RunService.
func (h *RunHandler) StartRun(ctx context.Context, req *connect.Request[bloomeryv1.StartRunRequest]) (*connect.Response[bloomeryv1.StartRunResponse], error) {
	v, err := h.svc.StartRun(ctx, actor(ctx), req.Header().Get(IdempotencyHeader), req.Msg.GetProject(), req.Msg.GetWorkflow(),
		req.Msg.GetInputs().AsMap())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.StartRunResponse{Run: toRun(v)}), nil
}

// GetRun implements RunService.
func (h *RunHandler) GetRun(ctx context.Context, req *connect.Request[bloomeryv1.GetRunRequest]) (*connect.Response[bloomeryv1.GetRunResponse], error) {
	v, err := h.svc.GetRun(ctx, actor(ctx), req.Msg.GetId())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.GetRunResponse{Run: toRun(v)}), nil
}

// ListRuns implements RunService.
func (h *RunHandler) ListRuns(ctx context.Context, req *connect.Request[bloomeryv1.ListRunsRequest]) (*connect.Response[bloomeryv1.ListRunsResponse], error) {
	var after *runs.Cursor
	if tok := req.Msg.GetPageToken(); tok != "" {
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		after = &runs.Cursor{}
		if err != nil || json.Unmarshal(raw, after) != nil {
			return nil, invalidArgument("page_token", "invalid page token")
		}
	}
	rows, next, err := h.svc.ListRuns(ctx, actor(ctx), req.Msg.GetProject(), req.Msg.GetStatus(), int(req.Msg.GetPageSize()), after)
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	resp := &bloomeryv1.ListRunsResponse{}
	for _, r := range rows {
		resp.Runs = append(resp.Runs, toRunRow(r))
	}
	if next != nil {
		raw, _ := json.Marshal(next)
		resp.NextPageToken = base64.RawURLEncoding.EncodeToString(raw)
	}
	return connect.NewResponse(resp), nil
}

// ListSchedules implements RunService (ADR 0036).
func (h *RunHandler) ListSchedules(ctx context.Context, req *connect.Request[bloomeryv1.ListSchedulesRequest]) (*connect.Response[bloomeryv1.ListSchedulesResponse], error) {
	views, err := h.svc.ListSchedules(ctx, actor(ctx), req.Msg.GetProject())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	resp := &bloomeryv1.ListSchedulesResponse{}
	for _, v := range views {
		sc := &bloomeryv1.Schedule{Name: v.Name, Workflow: v.Schedule.Workflow, Cron: v.Schedule.Cron,
			Timezone: v.Schedule.Timezone, Owner: v.Owner}
		if !v.Next.IsZero() {
			sc.NextSlot = timestamppb.New(v.Next)
		}
		if f := v.Last; f != nil {
			sc.Last = &bloomeryv1.ScheduleFire{Slot: timestamppb.New(f.Slot.Time), Outcome: f.Outcome, Detail: f.Detail}
			if f.RunID.Valid {
				sc.Last.RunId = audit.UUIDString(f.RunID)
				sc.Last.RunStatus = f.RunStatus
			}
		}
		resp.Schedules = append(resp.Schedules, sc)
	}
	return connect.NewResponse(resp), nil
}

// CancelRun implements RunService.
func (h *RunHandler) CancelRun(ctx context.Context, req *connect.Request[bloomeryv1.CancelRunRequest]) (*connect.Response[bloomeryv1.CancelRunResponse], error) {
	v, err := h.svc.CancelRun(ctx, actor(ctx), req.Msg.GetId(), req.Msg.GetReason())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.CancelRunResponse{Run: toRun(v)}), nil
}

// ResumeRun implements RunService.
func (h *RunHandler) ResumeRun(ctx context.Context, req *connect.Request[bloomeryv1.ResumeRunRequest]) (*connect.Response[bloomeryv1.ResumeRunResponse], error) {
	v, err := h.svc.ResumeRun(ctx, actor(ctx), req.Msg.GetId())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.ResumeRunResponse{Run: toRun(v)}), nil
}

// SendSignal implements RunService.
func (h *RunHandler) SendSignal(ctx context.Context, req *connect.Request[bloomeryv1.SendSignalRequest]) (*connect.Response[bloomeryv1.SendSignalResponse], error) {
	id, err := h.svc.SendSignal(ctx, actor(ctx), req.Header().Get(IdempotencyHeader), req.Msg.GetRunId(), req.Msg.GetName(),
		req.Msg.GetPayload().AsMap())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.SendSignalResponse{SignalId: id}), nil
}

// WatchRun implements RunService: it sends the run whenever it changes and
// returns after sending a finished run.
func (h *RunHandler) WatchRun(ctx context.Context, req *connect.Request[bloomeryv1.WatchRunRequest], stream *connect.ServerStream[bloomeryv1.WatchRunResponse]) error {
	who := actor(ctx)
	var last *bloomeryv1.Run
	t := time.NewTicker(watchPoll)
	defer t.Stop()
	for {
		v, err := h.svc.GetRun(ctx, who, req.Msg.GetId())
		if err != nil {
			return h.fail(ctx, err)
		}
		run := toRun(v)
		if last == nil || !proto.Equal(last, run) {
			if err := stream.Send(&bloomeryv1.WatchRunResponse{Run: run}); err != nil {
				return err
			}
			last = run
		}
		if engine.RunStatus(run.GetStatus()).Terminal() {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// ListInbox implements InboxService.
func (h *RunHandler) ListInbox(ctx context.Context, req *connect.Request[bloomeryv1.ListInboxRequest]) (*connect.Response[bloomeryv1.ListInboxResponse], error) {
	items, err := h.svc.ListInbox(ctx, actor(ctx), req.Msg.GetProject())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	resp := &bloomeryv1.ListInboxResponse{}
	for _, it := range items {
		resp.Items = append(resp.Items, &bloomeryv1.InboxItem{
			RunId: it.RunID, Project: it.Project, Workflow: it.Workflow, NodeId: it.Node.ID, NodeKey: runs.NodeRef(it.Node),
			Visit: int32(it.Node.Visit), Role: it.Role, Required: int32(it.Required), Approvals: int32(it.Approvals),
			Feedback: it.Node.Feedback, WaitingSince: timestamppb.New(runs.WaitingSince(it.Node)),
			Kind: it.Kind, CostUsd: it.Node.CostUSD, Files: it.Files, MissingRoles: it.Roles,
		})
		for _, a := range it.Artifacts {
			resp.Items[len(resp.Items)-1].Artifacts = append(resp.Items[len(resp.Items)-1].Artifacts, toArtifact(a))
		}
		if it.Form != nil {
			if f, err := structpb.NewStruct(it.Form); err == nil {
				resp.Items[len(resp.Items)-1].Form = f
			}
		}
		if it.Node.Error != nil && it.Kind == runs.InboxBudget {
			resp.Items[len(resp.Items)-1].Reason = it.Node.Error.Message
		}
	}
	return connect.NewResponse(resp), nil
}

// Approve implements InboxService.
func (h *RunHandler) Approve(ctx context.Context, req *connect.Request[bloomeryv1.ApproveRequest]) (*connect.Response[bloomeryv1.ApproveResponse], error) {
	v, err := h.svc.Approve(ctx, actor(ctx), req.Msg.GetRunId(), req.Msg.GetNodeKey(), req.Msg.GetComment())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.ApproveResponse{Run: toRun(v)}), nil
}

// SubmitForm implements InboxService.
func (h *RunHandler) SubmitForm(ctx context.Context, req *connect.Request[bloomeryv1.SubmitFormRequest]) (*connect.Response[bloomeryv1.SubmitFormResponse], error) {
	v, err := h.svc.SubmitForm(ctx, actor(ctx), req.Msg.GetRunId(), req.Msg.GetNodeKey(), req.Msg.GetValues().AsMap(), req.Msg.GetComment())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.SubmitFormResponse{Run: toRun(v)}), nil
}

// RaiseBudget implements InboxService.
func (h *RunHandler) RaiseBudget(ctx context.Context, req *connect.Request[bloomeryv1.RaiseBudgetRequest]) (*connect.Response[bloomeryv1.RaiseBudgetResponse], error) {
	m := req.Msg
	v, err := h.svc.RaiseBudget(ctx, actor(ctx), m.GetRunId(), m.GetNodeKey(), m.GetBudgetUsd(), m.GetComment())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.RaiseBudgetResponse{Run: toRun(v)}), nil
}

// Reject implements InboxService.
func (h *RunHandler) Reject(ctx context.Context, req *connect.Request[bloomeryv1.RejectRequest]) (*connect.Response[bloomeryv1.RejectResponse], error) {
	v, err := h.svc.Reject(ctx, actor(ctx), req.Msg.GetRunId(), req.Msg.GetNodeKey(), req.Msg.GetComment())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.RejectResponse{Run: toRun(v)}), nil
}

func toRunRow(r db.Run) *bloomeryv1.Run {
	out := &bloomeryv1.Run{
		Id: audit.UUIDString(r.ID), Project: r.Project, Workflow: r.Workflow, Status: r.Status,
		TriggeredBy: r.TriggeredBy, Branch: r.Branch, CreatedAt: timestamppb.New(r.CreatedAt.Time),
		CancelRequested: r.CancelRequestedBy.Valid,
	}
	if f, err := r.CostUsd.Float64Value(); err == nil && f.Valid {
		out.CostUsd = f.Float64
	}
	if f, err := r.BudgetUsd.Float64Value(); err == nil && f.Valid {
		out.BudgetUsd = &f.Float64
	}
	if r.HeldAt.Valid {
		out.HeldReason, out.HeldAt = r.HeldReason.String, timestamppb.New(r.HeldAt.Time)
	}
	if r.ParentRunID.Valid {
		out.ParentRunId, out.ParentNodeId = audit.UUIDString(r.ParentRunID), audit.UUIDString(r.ParentNodeID)
	}
	var outputs map[string]any
	if json.Unmarshal(r.Outputs, &outputs) == nil && outputs != nil {
		out.Outputs, _ = structpb.NewStruct(outputs)
	}
	if snap, err := engine.DecodeSnapshot(r.Snapshot); err == nil {
		out.WorkflowGeneration = snap.WorkflowGeneration
		out.Source, out.UntrustedInputs = snap.Source, snap.UntrustedInputs
	}
	var inputs map[string]any
	if json.Unmarshal(r.Inputs, &inputs) == nil {
		out.Inputs, _ = structpb.NewStruct(inputs)
	}
	if r.StartedAt.Valid {
		out.StartedAt = timestamppb.New(r.StartedAt.Time)
	}
	if r.FinishedAt.Valid {
		out.FinishedAt = timestamppb.New(r.FinishedAt.Time)
	}
	if len(r.Error) > 0 {
		var e engine.Error
		if json.Unmarshal(r.Error, &e) == nil {
			out.Error = toRunError(&e)
		}
	}
	return out
}

func toRun(v runs.View) *bloomeryv1.Run {
	out := toRunRow(v.Row)
	latest := map[string]engine.Task{} // tasks are in creation order
	changes := map[string]*bloomeryv1.ChangeSet{}
	for _, t := range v.State.Tasks {
		latest[t.NodeID] = t
		if c := t.Changes; t.Status == engine.TaskSucceeded && c != nil {
			changes[t.NodeID] = &bloomeryv1.ChangeSet{Files: c.Files, FileCount: int32(c.FileCount), //nolint:gosec // at most the repository's files
				Added: c.Added, Deleted: c.Deleted, Truncated: c.Truncated}
		}
	}
	children := map[string]string{}
	for _, c := range v.State.Children {
		children[c.NodeID] = c.ID
	}
	for _, n := range v.State.Nodes {
		pn := &bloomeryv1.NodeInstance{
			Id: n.ID, Key: n.Key, Visit: int32(n.Visit), Type: n.Type, Status: string(n.Status),
			Error: toRunError(n.Error), Feedback: n.Feedback, ReadyAt: timestamppb.New(n.ReadyAt),
			CostUsd: n.CostUSD, BudgetUsd: n.BudgetUSD, ParentId: n.ParentID, ChildRunId: children[n.ID], Changes: changes[n.ID],
		}
		if n.ItemIndex != nil {
			i := int32(*n.ItemIndex) //nolint:gosec // bounded by engine.MaxForeachItems
			pn.ItemIndex = &i
		}
		if n.Outputs != nil {
			pn.Outputs, _ = structpb.NewStruct(n.Outputs)
		}
		if n.StartedAt != nil {
			pn.StartedAt = timestamppb.New(*n.StartedAt)
		}
		if n.FinishedAt != nil {
			pn.FinishedAt = timestamppb.New(*n.FinishedAt)
		}
		if t, ok := latest[n.ID]; ok && t.Status == engine.TaskQueued {
			pn.QueuedOn = toPlacement(t.Kind, t.Pool, t.ReqLabels)
		}
		out.Nodes = append(out.Nodes, pn)
	}
	start, nodes, keys, edges := runs.Graph(v.Snap.Spec)
	g := &bloomeryv1.RunGraph{Start: start}
	for i, n := range nodes {
		g.Nodes = append(g.Nodes, &bloomeryv1.GraphNode{Key: keys[i], Type: n.Type})
	}
	for _, e := range edges {
		g.Edges = append(g.Edges, &bloomeryv1.GraphEdge{From: e.From, To: e.To, Kind: e.Kind})
	}
	out.Graph = g
	return out
}

// toPlacement is where a runner task runs; nil for action tasks, which
// the server runs itself (ADR 0042).
func toPlacement(kind, pool string, labels []string) *bloomeryv1.RunnerPlacement {
	if kind == engine.TaskKindAction {
		return nil
	}
	return &bloomeryv1.RunnerPlacement{Pool: pool, Labels: labels}
}

// ListTasks implements RunService.
func (h *RunHandler) ListTasks(ctx context.Context, req *connect.Request[bloomeryv1.ListTasksRequest]) (*connect.Response[bloomeryv1.ListTasksResponse], error) {
	tasks, err := h.svc.ListTasks(ctx, actor(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	resp := &bloomeryv1.ListTasksResponse{}
	for _, t := range tasks {
		r := t.Row
		pt := &bloomeryv1.Task{Id: audit.UUIDString(r.ID), NodeId: audit.UUIDString(r.NodeID), Kind: r.Kind, Status: r.Status,
			Attempt: r.Attempt, Error: toRunError(t.Error), Commit: t.Commit, CreatedAt: timestamppb.New(r.CreatedAt.Time),
			Placement: toPlacement(r.Kind, r.Pool, r.ReqLabels)}
		if f, err := r.CostUsd.Float64Value(); err == nil && f.Valid {
			pt.CostUsd = f.Float64
		}
		if r.StartedAt.Valid {
			pt.StartedAt = timestamppb.New(r.StartedAt.Time)
		}
		if r.FinishedAt.Valid {
			pt.FinishedAt = timestamppb.New(r.FinishedAt.Time)
		}
		resp.Tasks = append(resp.Tasks, pt)
	}
	return connect.NewResponse(resp), nil
}

// GetTaskLogs implements RunService.
func (h *RunHandler) GetTaskLogs(ctx context.Context, req *connect.Request[bloomeryv1.GetTaskLogsRequest]) (*connect.Response[bloomeryv1.GetTaskLogsResponse], error) {
	m := req.Msg
	rows, err := h.svc.TaskLogs(ctx, actor(ctx), m.GetRunId(), m.GetTaskId(), m.GetAfterSeq(), m.GetLimit())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	resp := &bloomeryv1.GetTaskLogsResponse{}
	for _, r := range rows {
		resp.Chunks = append(resp.Chunks, &bloomeryv1.TaskLogLine{Seq: r.Seq, Stream: r.Stream,
			Data: strings.ToValidUTF8(string(r.Data), "\uFFFD"), Time: timestamppb.New(r.CreatedAt.Time)})
	}
	return connect.NewResponse(resp), nil
}

func toRunError(e *engine.Error) *bloomeryv1.RunError {
	if e == nil {
		return nil
	}
	return &bloomeryv1.RunError{Code: e.Code, Message: e.Message, Node: e.Node}
}

// ListArtifacts implements RunService.
func (h *RunHandler) ListArtifacts(ctx context.Context, req *connect.Request[bloomeryv1.ListArtifactsRequest]) (*connect.Response[bloomeryv1.ListArtifactsResponse], error) {
	arts, err := h.svc.ListArtifacts(ctx, actor(ctx), req.Msg.GetRunId())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	out := make([]*bloomeryv1.Artifact, len(arts))
	for i, a := range arts {
		out[i] = toArtifact(a)
	}
	return connect.NewResponse(&bloomeryv1.ListArtifactsResponse{Artifacts: out}), nil
}

// GetArtifact implements RunService.
func (h *RunHandler) GetArtifact(ctx context.Context, req *connect.Request[bloomeryv1.GetArtifactRequest]) (*connect.Response[bloomeryv1.GetArtifactResponse], error) {
	a, content, err := h.svc.GetArtifact(ctx, actor(ctx), req.Msg.GetRunId(), req.Msg.GetId())
	if err != nil {
		return nil, h.fail(ctx, err)
	}
	return connect.NewResponse(&bloomeryv1.GetArtifactResponse{Artifact: toArtifact(a), Content: content}), nil
}

func toArtifact(a runs.Artifact) *bloomeryv1.Artifact {
	out := &bloomeryv1.Artifact{
		Id: audit.UUIDString(a.ID), RunId: audit.UUIDString(a.RunID), NodeKey: a.NodeKey, Visit: a.Visit,
		Name: a.Name, Path: a.Path, Sha256: hex.EncodeToString(a.Sha256), Size: a.Size, MediaType: a.MediaType,
		CreatedAt: timestamppb.New(a.CreatedAt.Time),
	}
	if a.TaskID.Valid {
		out.TaskId = audit.UUIDString(a.TaskID)
	}
	if a.ItemIndex.Valid {
		out.ItemIndex = &a.ItemIndex.Int32
	}
	return out
}
