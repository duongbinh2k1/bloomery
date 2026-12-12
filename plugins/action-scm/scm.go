// Package actionscm holds the builtin SCM actions (DESIGN §23.1):
// `scm.openMergeRequest` and `scm.comment`.
//
// It may only import pkg/.
package actionscm

import (
	"context"
	"errors"
	"fmt"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/action"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/scm"
)

// Action names.
const (
	OpenMergeRequest = "scm.openMergeRequest"
	Comment          = "scm.comment"
)

// OutputMergeRequest is the output key holding the opened merge request:
// {id, url, sourceSha, sourceBranch, targetBranch}. The server records it.
const OutputMergeRequest = "mergeRequest"

func init() {
	action.Builtins.Register(OpenMergeRequest, func(context.Context, plugin.Config, plugin.Host) (action.Action, error) { return openMR{}, nil })
	action.Builtins.Register(Comment, func(context.Context, plugin.Config, plugin.Host) (action.Action, error) { return comment{}, nil })
}

type openMR struct{}

func (openMR) Info() action.Info { return action.Info{Name: OpenMergeRequest} }

// Execute opens a merge request from the run branch. `with`: title
// (default "Bloomery run <id>"), description, targetBranch (default the
// project's default branch).
func (openMR) Execute(ctx context.Context, req action.Request) (action.Result, error) {
	if req.SCM == nil {
		return action.Result{}, errors.New("scm.openMergeRequest: no SCM provider for the project")
	}
	title := str(req.With, "title", "Bloomery run "+req.RunID)
	target := str(req.With, "targetBranch", req.DefaultBranch)
	desc := str(req.With, "description", fmt.Sprintf("Opened by Bloomery for run %s (node %s).", req.RunID, req.NodeKey))
	mr, err := req.SCM.OpenMergeRequest(ctx, scm.MRRequest{
		Repo: req.Repo, SourceBranch: req.RunBranch, TargetBranch: target,
		Title: title, Description: desc, IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		return action.Result{}, fmt.Errorf("scm.openMergeRequest: %w", err)
	}
	return action.Result{Outputs: map[string]any{OutputMergeRequest: map[string]any{
		"id": mr.ID, "url": mr.URL, "sourceSha": mr.SourceSHA,
		"sourceBranch": req.RunBranch, "targetBranch": target,
	}}}, nil
}

type comment struct{}

func (comment) Info() action.Info { return action.Info{Name: Comment} }

// Execute comments on a merge request. `with`: mergeRequest (id), body.
func (comment) Execute(ctx context.Context, req action.Request) (action.Result, error) {
	if req.SCM == nil {
		return action.Result{}, errors.New("scm.comment: no SCM provider for the project")
	}
	id, body := str(req.With, "mergeRequest", ""), str(req.With, "body", "")
	if id == "" || body == "" {
		return action.Result{}, errors.New("scm.comment: with.mergeRequest and with.body are required")
	}
	if err := req.SCM.CommentMergeRequest(ctx, scm.MRRef{Repo: req.Repo, ID: id}, body); err != nil {
		return action.Result{}, fmt.Errorf("scm.comment: %w", err)
	}
	return action.Result{Outputs: map[string]any{}}, nil
}

func str(m map[string]any, key, def string) string {
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	return def
}
