package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/harness"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// integrateSpec is a foreach's integrate task (DESIGN §18.1).
type integrateSpec struct {
	Strategy   string   `json:"strategy"`
	OnConflict string   `json:"onConflict"`
	Branches   []string `json:"branches"`
}

// integrate.onConflict values (ADR 0047).
const (
	onConflictFail     = "fail"
	onConflictAgentFix = "agentFix"
)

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
// (ADR 0045), and pushes it. A conflict fails the task with the
// conflicting files, unless onConflict is agentFix: then the JobSpec's
// agent resolves it in a sandbox (ADR 0047). Each merge commit carries
// the task trailers, so a re-leased task that already pushed is
// recognised by previous().
func (x *execution) integrate(ctx context.Context, ws *workspace) (outcome, error) {
	in := x.spec.Integrate
	switch {
	case in == nil || len(in.Branches) == 0:
		return outcome{}, fail("invalid_jobspec", "integrate task without branches")
	case in.OnConflict != "" && in.OnConflict != onConflictFail && in.OnConflict != onConflictAgentFix:
		return outcome{}, fail("unsupported", "integrate.onConflict %q is not supported (fail or agentFix)", in.OnConflict)
	case in.OnConflict == onConflictAgentFix && x.spec.Agent == nil:
		return outcome{}, fail("invalid_jobspec", "integrate.onConflict agentFix without an agent section")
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
	if in.OnConflict == onConflictAgentFix {
		release, err := x.routeMCP(ctx)
		if err != nil {
			return outcome{}, err
		}
		defer release()
	}
	box := &mergeBox{x: x, ws: ws}
	defer func() { _ = box.close(ctx) }()
	var usage harness.Usage
	for _, br := range in.Branches {
		u, err := x.mergeBranch(ctx, ws, box, in.OnConflict, br)
		usage = addUsage(usage, u)
		if err != nil {
			return outcome{usage: usage}, err
		}
	}
	head, err := ws.rev(ctx, "HEAD")
	if err != nil {
		return outcome{usage: usage}, fail(codeIntegrate, "%v", err)
	}
	var report []*bloomeryv1.ArtifactRef
	if v := x.spec.Verify; v != nil && v.Enabled {
		err := x.verifyMerged(ctx, ws, box, v, head)
		report = x.uploadReport(ctx)
		if err != nil {
			return outcome{artifacts: report, usage: usage}, err
		}
	}
	if _, err := ws.g(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/"+ws.PushRef); err != nil {
		return outcome{usage: usage}, fail("push_failed", "%v", err)
	}
	x.system(ctx, "pushed %s at %s", ws.PushRef, head)
	changes, err := x.listChanges(ctx, ws, head)
	if err != nil {
		return outcome{usage: usage}, err
	}
	merged := make([]any, len(in.Branches))
	for i, b := range in.Branches {
		merged[i] = b
	}
	out := outcome{commit: head, outputs: map[string]any{"merged": merged}, artifacts: report, changes: changes, usage: usage}
	if len(x.resolved) > 0 {
		resolved := make([]any, len(x.resolved))
		for i, r := range x.resolved {
			resolved[i] = map[string]any{"branch": r.Branch, "files": toAnyStrings(r.Files)}
		}
		out.outputs["resolved"] = resolved
	}
	if moved != nil {
		out.outputs["baseMoved"] = moved
	}
	return out, nil
}

// mergeBranch merges one child branch; under agentFix a conflict is
// resolved by the agent and committed as the merge.
func (x *execution) mergeBranch(ctx context.Context, ws *workspace, box *mergeBox, onConflict, br string) (harness.Usage, error) {
	ref := "refs/remotes/origin/" + br
	if _, err := ws.rev(ctx, ref); err != nil {
		return harness.Usage{}, fail(codeIntegrate, "branch %s does not exist", br)
	}
	msg := fmt.Sprintf("bloomery: merge %s into %s\n\n%s: %s\n%s: %s\n%s: %s\n", br, ws.PushRef,
		TrailerTask, x.spec.TaskID, TrailerRun, x.spec.RunID, TrailerNode, x.spec.NodeKey)
	_, err := ws.g(ctx, "merge", "--no-ff", "--no-edit", "-m", msg, ref)
	if err == nil {
		x.system(ctx, "merged %s", br)
		return harness.Usage{}, nil
	}
	out, _ := ws.g(ctx, "diff", "--name-only", "-z", "--diff-filter=U")
	files := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
	if len(files) == 0 {
		_, _ = ws.g(ctx, "merge", "--abort")
		return harness.Usage{}, fail(codeIntegrate, "merge %s: %v", br, err)
	}
	list := strings.Join(files, ", ")
	x.system(ctx, "merging %s conflicts in %s", br, list)
	if onConflict != onConflictAgentFix {
		_, _ = ws.g(ctx, "merge", "--abort")
		return harness.Usage{}, fail(CodeMergeConflict, "merging %s into %s conflicts in: %s", br, ws.PushRef, list)
	}
	u, err := x.resolveConflict(ctx, ws, box, br, files)
	if err != nil {
		return u, err
	}
	if err := ws.stage(ctx); err != nil {
		return u, fail(codeIntegrate, "stage the resolution: %v", err)
	}
	if _, err := ws.g(ctx, "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
		return u, fail(codeIntegrate, "commit the resolution of %s: %v", br, err)
	}
	x.resolved = append(x.resolved, evidence.ResolvedConflict{Branch: br, Files: files})
	x.system(ctx, "merged %s; the agent resolved %s", br, list)
	return u, nil
}

// resolveConflict runs the agent once on a merge left in progress (ADR
// 0047), then checks outside the sandbox that no conflict marker is left,
// that it touched no protected path and that what it wrote holds no
// secret. Any failure fails the task with merge_conflict.
func (x *execution) resolveConflict(ctx context.Context, ws *workspace, box *mergeBox, br string, files []string) (harness.Usage, error) {
	conflict := func(format string, a ...any) error {
		return fail(CodeMergeConflict, "merging %s into %s conflicts in: %s; %s", br, ws.PushRef, strings.Join(files, ", "), fmt.Sprintf(format, a...))
	}
	if b := x.spec.Budget; b != nil && b.MaxUSD <= 0 {
		return harness.Usage{}, conflict("the budget is spent, so no agent resolved it")
	}
	// The agent's changes are what differs from the merge as git left it,
	// markers included.
	before, err := ws.tree(ctx)
	if err != nil {
		return harness.Usage{}, fail(codeIntegrate, "snapshot the merge: %v", err)
	}
	x.changed = func(ctx context.Context) ([]string, error) { return ws.changedSince(ctx, before) }
	x.workTree = ws
	sb, h, err := box.agent(ctx)
	if err != nil {
		return harness.Usage{}, err
	}
	a := x.spec.Agent
	prompt := fmt.Sprintf("%s\n\nMerging %s into %s. Conflicting files:\n- %s\n", a.Prompt, br, ws.PushRef, strings.Join(files, "\n- "))
	stdout, stderr := x.logs.stream("stdout"), x.logs.stream("stderr")
	guard := &verifySpec{ProtectedPaths: x.protectedPaths()} // no review: a hit fails
	res, err := x.agentLoop(ctx, sb, h, guard, harness.RunRequest{Prompt: prompt, SystemPrompt: a.systemPrompt(),
		TaskID: x.spec.TaskID, NodeKey: x.spec.workKey(), Env: x.dataEnv, Stdout: stdout, Stderr: stderr})
	if err != nil {
		return res.Usage, err
	}
	// Nothing the agent left running may change the merge between the
	// checks below and the commit (ADR 0077); a later merge or the checks
	// open a new box.
	if err := box.close(ctx); err != nil {
		return res.Usage, fail("sandbox_failed", "stop the sandbox before checking the resolution: %v", err)
	}
	if err := x.checkProtected(ctx, guard.ProtectedPaths); err != nil {
		return res.Usage, err
	}
	if left := withMarkers(ws.Dir, files); len(left) > 0 {
		return res.Usage, conflict("the agent left conflict markers in %s", strings.Join(left, ", "))
	}
	if err := x.mcpViolations(); err != nil {
		return res.Usage, err
	}
	if err := x.scanSecrets(ctx, ws.Dir, x.secretAllow()); err != nil {
		return res.Usage, err
	}
	return res.Usage, nil
}

// protectedPaths are the JobSpec's protected globs; a merge has no review
// step, so touching one fails the task.
func (x *execution) protectedPaths() []string {
	if x.spec.Verify == nil {
		return nil
	}
	return x.spec.Verify.ProtectedPaths
}

// conflictMarker matches the start or end of a conflict hunk.
var conflictMarker = regexp.MustCompile(`(?m)^(<{7}|>{7})( |$)`)

// withMarkers lists the files that still hold a conflict marker; a file
// the agent deleted holds none.
func withMarkers(dir string, files []string) []string {
	var left []string
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err == nil && conflictMarker.Match(data) {
			left = append(left, f)
		}
	}
	return left
}

// mergeBox is the sandbox an integrate task opens the first time it needs
// one, to resolve a conflict or to check the merged commit, and closes at
// the end. The work tree is mounted; the git directory stays outside.
type mergeBox struct {
	x  *execution
	ws *workspace
	sb sandbox.Sandbox
	h  harness.Harness
}

func (m *mergeBox) sandbox(ctx context.Context) (sandbox.Sandbox, error) {
	if m.sb != nil {
		return m.sb, nil
	}
	sb, err := m.x.sandbox(ctx, m.ws.Dir, true)
	if err != nil {
		return nil, fail("sandbox_failed", "%v", err)
	}
	m.sb = sb
	if err := m.x.provisionData(ctx, sb); err != nil {
		return nil, err
	}
	if err := m.x.setup(ctx, sb); err != nil {
		return nil, err
	}
	return sb, nil
}

// agent is the sandbox with the JobSpec's agent prepared in it, once.
func (m *mergeBox) agent(ctx context.Context) (sandbox.Sandbox, harness.Harness, error) {
	sb, err := m.sandbox(ctx)
	if err != nil {
		return nil, nil, err
	}
	if m.h == nil {
		if m.h, _, err = m.x.prepareAgent(ctx, sb); err != nil {
			return nil, nil, err
		}
	}
	return sb, m.h, nil
}

// close destroys the box; the next sandbox() opens a new one, with the
// agent prepared again if it is needed.
func (m *mergeBox) close(ctx context.Context) error {
	if m.sb == nil {
		return nil
	}
	sb := m.sb
	m.sb, m.h = nil, nil
	return m.x.destroy(ctx, sb)
}

func toAnyStrings(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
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
// like the children's (ADR 0045). There is no fix round. With freshSandbox,
// a box an agent resolved conflicts in is closed and the checks run in a
// new one (ADR 0051).
func (x *execution) verifyMerged(ctx context.Context, ws *workspace, box *mergeBox, v *verifySpec, head string) error {
	var failed string
	if v.FreshSandbox && x.agentRan {
		_ = box.close(ctx)
		var err error
		if failed, err = x.freshChecks(ctx, ws, head); err != nil {
			return err
		}
	} else {
		sb, err := box.sandbox(ctx)
		if err != nil {
			return err
		}
		checks, err := x.runChecks(ctx, sb, v)
		if err != nil {
			return err
		}
		x.report = &verifyReport{Result: statusPassed, Checks: checks}
		if slices.ContainsFunc(checks, func(c checkResult) bool { return c.Status == statusFailed }) {
			x.report.Result = statusFailed
			failed = failedNames(checks)
		}
	}
	if failed != "" {
		return fail(CodeIntegrateVerify, "the merged commit fails %s; nothing was pushed", failed)
	}
	x.system(ctx, "the merged commit passed the checks")
	return nil
}
