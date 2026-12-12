package api

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/knowledge"
)

// ListLessons implements KnowledgeService.ListLessons.
func (h *KnowledgeHandler) ListLessons(ctx context.Context, req *connect.Request[bloomeryv1.ListLessonsRequest]) (*connect.Response[bloomeryv1.ListLessonsResponse], error) {
	ls, err := h.svc.Lessons(ctx, actor(ctx), knowledge.LessonFilter{State: req.Msg.GetState(), Scope: req.Msg.GetScope()})
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	out := &bloomeryv1.ListLessonsResponse{Lessons: make([]*bloomeryv1.Lesson, len(ls))}
	for i, l := range ls {
		out.Lessons[i] = lessonPB(l)
	}
	return connect.NewResponse(out), nil
}

// ApproveLesson implements KnowledgeService.ApproveLesson.
func (h *KnowledgeHandler) ApproveLesson(ctx context.Context, req *connect.Request[bloomeryv1.ApproveLessonRequest]) (*connect.Response[bloomeryv1.ApproveLessonResponse], error) {
	l, err := h.svc.DecideLesson(ctx, actor(ctx), req.Msg.GetId(), true, req.Msg.GetComment())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.ApproveLessonResponse{Lesson: lessonPB(l)}), nil
}

// RejectLesson implements KnowledgeService.RejectLesson.
func (h *KnowledgeHandler) RejectLesson(ctx context.Context, req *connect.Request[bloomeryv1.RejectLessonRequest]) (*connect.Response[bloomeryv1.RejectLessonResponse], error) {
	l, err := h.svc.DecideLesson(ctx, actor(ctx), req.Msg.GetId(), false, req.Msg.GetComment())
	if err != nil {
		return nil, toConnectError(ctx, h.log, err)
	}
	return connect.NewResponse(&bloomeryv1.RejectLessonResponse{Lesson: lessonPB(l)}), nil
}

func lessonPB(l knowledge.Lesson) *bloomeryv1.Lesson {
	out := &bloomeryv1.Lesson{Id: l.ID, Scope: l.Scope, Project: l.Project, RunId: l.RunID, TaskId: l.TaskID, NodeKey: l.NodeKey,
		ProposedBy: l.ProposedBy, Title: l.Title, Body: l.Body, Digest: l.Digest, State: l.State, DecidedBy: l.DecidedBy,
		Comment: l.Comment, CreatedAt: timestamppb.New(l.CreatedAt), CanDecide: l.CanDecide}
	if !l.DecidedAt.IsZero() {
		out.DecidedAt = timestamppb.New(l.DecidedAt)
	}
	return out
}
