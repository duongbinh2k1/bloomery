package runner

import (
	"context"
	"io"
	"path"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/evidence"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// EnvHoldout names the directory of the pack's holdout bundle while its
// command runs (ADR 0058).
const EnvHoldout = "BLOOMERY_HOLDOUT"

// holdoutDir is where the holdout bundles are written, next to the task's
// workspace under its root, only once the agent's sandbox is gone.
const holdoutDir = "holdout"

// holdoutRef is a JobSpec verify.holdouts entry (ADR 0058).
type holdoutRef struct {
	Pack   string `json:"pack"`
	Digest string `json:"digest"`
	Run    string `json:"run"`
}

// prepareHoldouts downloads the task's holdout bundles into dir/<pack>
// with read-only files. It is called after the agent's sandbox is
// destroyed: no sandbox an agent works in ever mounts them.
func (x *execution) prepareHoldouts(ctx context.Context, dir string) error {
	for _, ref := range x.spec.Verify.Holdouts {
		if !filepath.IsLocal(ref.Pack) || filepath.Base(ref.Pack) != ref.Pack {
			return fail("holdout_failed", "holdout: invalid pack name %q", ref.Pack)
		}
		var data []byte
		if err := retryTransient(ctx, x.log, "fetch holdout of "+ref.Pack, func() error {
			resp, err := x.r.client.FetchCheckRules(ctx, connect.NewRequest(&bloomeryv1.FetchCheckRulesRequest{
				TaskId: x.spec.TaskID, LeaseId: x.lease.GetLeaseId(), Digest: ref.Digest}))
			if err != nil {
				return err
			}
			data = resp.Msg.GetBundle()
			return nil
		}); err != nil {
			return fail("holdout_failed", "fetch the holdout of pack %s: %v", ref.Pack, err)
		}
		b, err := bundle.Open(data, ref.Digest)
		if err != nil {
			return fail("holdout_failed", "holdout of pack %s: %v", ref.Pack, err)
		}
		if err := writeReadOnly(filepath.Join(dir, ref.Pack), b.Files); err != nil {
			return fail("holdout_failed", "holdout of pack %s: %v", ref.Pack, err)
		}
	}
	x.holdoutDir = dir
	return nil
}

// holdoutMount is the read-only mount of the holdout bundles, once they
// are prepared.
func (x *execution) holdoutMount() (sandbox.Mount, bool) {
	if x.holdoutDir == "" {
		return sandbox.Mount{}, false
	}
	return sandbox.Mount{Source: x.holdoutDir, Target: api.HoldoutMount, ReadOnly: true}, true
}

// runHoldouts runs each pack's holdout command in sb. Their output is
// discarded: not in the task log, the verify report or the attestation,
// so nothing an agent later reads can fit the code to them. Only whether
// each passed is kept. It returns the packs whose holdout failed.
func (x *execution) runHoldouts(ctx context.Context, sb sandbox.Sandbox) ([]string, error) {
	var failed []string
	for _, ref := range x.spec.Verify.Holdouts {
		env := map[string]string{EnvHoldout: path.Join(api.HoldoutMount, ref.Pack)}
		for k, v := range x.dataEnv {
			env[k] = v
		}
		start := time.Now()
		res, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", ref.Run}, Env: env, Stdout: io.Discard, Stderr: io.Discard})
		if err != nil {
			return nil, fail("holdout_failed", "holdout of pack %s: %v", ref.Pack, err)
		}
		r := evidence.HoldoutResult{Pack: ref.Pack, Digest: ref.Digest, Passed: res.ExitCode == 0, DurationMs: time.Since(start).Milliseconds()}
		x.holdouts = append(x.holdouts, r)
		status := statusPassed
		if !r.Passed {
			status = statusFailed
			failed = append(failed, ref.Pack)
		}
		x.system(ctx, "holdout checks of pack %s: %s", ref.Pack, status)
	}
	return failed, nil
}
