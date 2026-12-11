package runner

import (
	"context"
	"fmt"
	"strings"
)

// integrateSpec is a foreach's integrate task (DESIGN §18.1).
type integrateSpec struct {
	Strategy   string   `json:"strategy"`
	OnConflict string   `json:"onConflict"`
	Branches   []string `json:"branches"`
}

// Error codes of integrate tasks.
const (
	// CodeMergeConflict carries the conflicting files in its message.
	CodeMergeConflict = "merge_conflict"
	codeIntegrate     = "integrate_failed"
)

// integrate merges the children's branches into the run branch, in order,
// with --no-ff, and pushes it. A conflict aborts the merge and fails the
// task with the conflicting files (onConflict: fail; agentFix is v0.2).
// Each merge commit carries the task trailers, so a re-leased task that
// already pushed is recognised by previous().
func (x *execution) integrate(ctx context.Context, ws *workspace) (outcome, error) {
	in := x.spec.Integrate
	switch {
	case in == nil || len(in.Branches) == 0:
		return outcome{}, fail("invalid_jobspec", "integrate task without branches")
	case in.OnConflict != "" && in.OnConflict != "fail":
		return outcome{}, fail("unsupported", "integrate.onConflict %q is not supported (only fail)", in.OnConflict)
	case in.Strategy != "" && in.Strategy != "sequential":
		return outcome{}, fail("unsupported", "integrate.strategy %q is not supported (only sequential)", in.Strategy)
	}
	for _, br := range in.Branches {
		ref := "refs/remotes/origin/" + br
		if _, err := ws.rev(ctx, ref); err != nil {
			return outcome{}, fail(codeIntegrate, "branch %s does not exist", br)
		}
		msg := fmt.Sprintf("bloomery: merge %s into %s\n\n%s: %s\n%s: %s\n%s: %s\n", br, ws.PushRef,
			TrailerTask, x.spec.TaskID, TrailerRun, x.spec.RunID, TrailerNode, x.spec.NodeKey)
		if _, err := ws.g(ctx, "merge", "--no-ff", "--no-edit", "-m", msg, ref); err != nil {
			files, _ := ws.g(ctx, "diff", "--name-only", "--diff-filter=U")
			_, _ = ws.g(ctx, "merge", "--abort")
			if files = strings.TrimSpace(files); files != "" {
				list := strings.Join(strings.Fields(files), ", ")
				x.system(ctx, "merging %s conflicts in %s", br, list)
				return outcome{}, fail(CodeMergeConflict, "merging %s into %s conflicts in: %s", br, ws.PushRef, list)
			}
			return outcome{}, fail(codeIntegrate, "merge %s: %v", br, err)
		}
		x.system(ctx, "merged %s", br)
	}
	head, err := ws.rev(ctx, "HEAD")
	if err != nil {
		return outcome{}, fail(codeIntegrate, "%v", err)
	}
	if _, err := ws.g(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+ws.PushRef); err != nil {
		return outcome{}, fail("push_failed", "%v", err)
	}
	x.system(ctx, "pushed %s at %s", ws.PushRef, head)
	merged := make([]any, len(in.Branches))
	for i, b := range in.Branches {
		merged[i] = b
	}
	return outcome{commit: head, outputs: map[string]any{"merged": merged}}, nil
}
