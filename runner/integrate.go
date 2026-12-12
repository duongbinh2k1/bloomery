package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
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
	// CodeBaseMoved fails a task whose default branch moved under
	// onBaseMoved: fail.
	CodeBaseMoved = "base_moved"
	// CodeIntegrateVerify fails an integrate task whose merged commit did
	// not pass the checks; nothing was pushed (ADR 0045).
	CodeIntegrateVerify = "integrate_verify_failed"
)

// integrate merges the children's branches into the run branch, in order,
// with --no-ff, checks the merged commit when the JobSpec has verify on
// (ADR 0045), and pushes it. A conflict aborts the merge and fails the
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
	moved, err := x.baseMoved(ctx, ws)
	if err != nil {
		return outcome{}, err
	}
	if moved != nil && x.spec.Repo.OnBaseMoved == "fail" {
		x.system(ctx, "%s moved from %s to %s since the run started; onBaseMoved is fail", moved["defaultBranch"], moved["baseCommit"], moved["head"])
		return outcome{outputs: map[string]any{"baseMoved": moved}},
			fail(CodeBaseMoved, "%s moved from %s to %s since the run started (onBaseMoved: fail)", moved["defaultBranch"], moved["baseCommit"], moved["head"])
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
	var report []*bloomeryv1.ArtifactRef
	if v := x.spec.Verify; v != nil && v.Enabled {
		err := x.verifyMerged(ctx, ws, v)
		report = x.uploadReport(ctx)
		if err != nil {
			return outcome{artifacts: report}, err
		}
	}
	if _, err := ws.g(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+ws.PushRef); err != nil {
		return outcome{}, fail("push_failed", "%v", err)
	}
	x.system(ctx, "pushed %s at %s", ws.PushRef, head)
	changes, err := x.listChanges(ctx, ws, head)
	if err != nil {
		return outcome{}, err
	}
	merged := make([]any, len(in.Branches))
	for i, b := range in.Branches {
		merged[i] = b
	}
	out := outcome{commit: head, outputs: map[string]any{"merged": merged}, artifacts: report, changes: changes}
	if moved != nil {
		out.outputs["baseMoved"] = moved
	}
	return out, nil
}

// baseMoved compares the default branch with the run's base commit; nil
// when it has not moved (or the JobSpec names no default branch).
func (x *execution) baseMoved(ctx context.Context, ws *workspace) (map[string]any, error) {
	r := x.spec.Repo
	if r.DefaultBranch == "" || r.BaseCommit == "" {
		return nil, nil
	}
	head, err := ws.rev(ctx, "refs/remotes/origin/"+r.DefaultBranch)
	if err != nil {
		return nil, fail(codeIntegrate, "default branch %s not found", r.DefaultBranch)
	}
	if head == r.BaseCommit {
		return nil, nil
	}
	return map[string]any{"defaultBranch": r.DefaultBranch, "baseCommit": r.BaseCommit, "head": head}, nil
}

// verifyMerged runs the checks on the merged commit in a sandbox built
// like the children's (ADR 0045). There is no fix round: no agent runs in
// an integrate task.
func (x *execution) verifyMerged(ctx context.Context, ws *workspace, v *verifySpec) error {
	sb, err := x.sandbox(ctx, ws.Dir)
	if err != nil {
		return fail("sandbox_failed", "%v", err)
	}
	defer func() {
		if err := sb.Destroy(context.WithoutCancel(ctx)); err != nil {
			x.log.WarnContext(ctx, "destroy sandbox", "error", err)
		}
	}()
	if err := x.provisionData(ctx, sb); err != nil {
		return err
	}
	if err := x.setup(ctx, sb); err != nil {
		return err
	}
	checks, err := x.runChecks(ctx, sb, v)
	if err != nil {
		return err
	}
	x.report = &verifyReport{Result: statusPassed, Checks: checks}
	if slices.ContainsFunc(checks, func(c checkResult) bool { return c.Status == statusFailed }) {
		x.report.Result = statusFailed
		return fail(CodeIntegrateVerify, "the merged commit fails %s; nothing was pushed", failedNames(checks))
	}
	x.system(ctx, "the merged commit passed the checks")
	return nil
}
