package runner

import (
	"context"
	"crypto/sha256"
	"strings"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/glob"
)

// Protected paths (DESIGN §17.1, ADR 0013, ADR 0040).
const (
	codeProtectedPath = "protected_path_modified"
	protectedReview   = "review"
	// ProtectedDiffArtifact is the diff of the protected files a change
	// touches under review; reviewers read it before approving.
	ProtectedDiffArtifact = "protected-changes"
	// ProtectedDiffPath is where the diff is uploaded; it is never in the
	// workspace or the commit.
	ProtectedDiffPath = ".bloomery/protected-changes.diff"
	maxProtectedDiff  = 1 << 20
)

// checkProtected fails the task when the agent changed a protected path.
// It runs after every agent round under onProtectedChange: fail, verify or
// not, so a later round cannot hide an edit by reverting it.
func (x *execution) checkProtected(ctx context.Context, globs []string) error {
	hit, err := x.protectedHits(ctx, globs)
	if err != nil {
		return err
	}
	if len(hit) > 0 {
		return fail(codeProtectedPath, "the agent modified protected path(s): %s", strings.Join(hit, ", "))
	}
	return nil
}

// protectedHits lists the workspace's changes (git, outside the sandbox)
// that match a protected glob.
func (x *execution) protectedHits(ctx context.Context, globs []string) ([]string, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	if x.changed == nil {
		return nil, fail("runner_error", "protected paths are set but the workspace cannot list changes")
	}
	changed, err := x.changed(ctx)
	if err != nil {
		return nil, fail("workspace_failed", "list changes: %v", err)
	}
	var hit []string
	for _, p := range changed {
		if uncommitted(p) { // the harness's own state, knowledge, lessons: not part of the change
			continue
		}
		for _, g := range globs {
			if glob.Match(g, p) {
				hit = append(hit, p)
				break
			}
		}
	}
	return hit, nil
}

// reviewHits are the protected paths the final change touches when they
// wait for approval rather than fail the task (ADR 0040). What counts is
// what gets committed: an edit reverted in a later round lands nothing.
func (x *execution) reviewHits(ctx context.Context) ([]string, error) {
	if x.spec.Kind != kindAgent || !x.spec.Verify.review() {
		return nil, nil
	}
	hits, err := x.protectedHits(ctx, x.spec.Verify.ProtectedPaths)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 {
		x.system(ctx, "protected path(s) changed, waiting for review by %s: %s",
			strings.Join(x.spec.Verify.ReviewRoles, ", "), strings.Join(hits, ", "))
	}
	return hits, nil
}

// uploadProtectedDiff uploads the diff of the reviewed files from the
// task's base to its commit, cut at 1 MiB. Best effort: reviewers still
// have the file list and the pushed branch.
func (x *execution) uploadProtectedDiff(ctx context.Context, ws *workspace, commit string, files []string) []*bloomeryv1.ArtifactRef {
	args := append([]string{"diff", "--no-color", ws.Base + ".." + commit, "--"}, files...)
	diff, err := ws.g(ctx, args...)
	if err != nil {
		x.log.WarnContext(ctx, "diff protected changes", "task_id", x.spec.TaskID, "error", err)
		return nil
	}
	if len(diff) > maxProtectedDiff {
		diff = diff[:maxProtectedDiff] + "\n[diff cut at 1 MiB]\n"
	}
	data := []byte(diff)
	sum := sha256.Sum256(data)
	const mt = "text/x-diff"
	req := &bloomeryv1.UploadArtifactRequest{
		TaskId: x.spec.TaskID, LeaseId: x.lease.GetLeaseId(), Path: ProtectedDiffPath, MediaType: mt, Sha256: sum[:], Content: data,
	}
	if err := retryTransient(ctx, x.log, "upload protected diff", func() error {
		_, err := x.r.client.UploadArtifact(ctx, connect.NewRequest(req))
		return err
	}); err != nil {
		x.log.WarnContext(ctx, "upload protected diff", "task_id", x.spec.TaskID, "error", err)
		return nil
	}
	return []*bloomeryv1.ArtifactRef{{Name: ProtectedDiffArtifact, Path: ProtectedDiffPath, Sha256: sum[:], Size: int64(len(data)), MediaType: mt}}
}

// finalProtected checks the protected paths once more on the final work
// tree, after the agent's sandbox is gone: the check after the last round
// raced with anything the agent left running (ADR 0077). Under review it
// returns the hits; otherwise a hit fails the task.
func (x *execution) finalProtected(ctx context.Context) ([]string, error) {
	if x.spec.Kind != kindAgent || x.spec.Verify == nil {
		return nil, nil
	}
	if x.spec.Verify.review() {
		return x.reviewHits(ctx)
	}
	return nil, x.checkProtected(ctx, x.spec.Verify.ProtectedPaths)
}
