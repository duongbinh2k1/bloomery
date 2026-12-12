package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/pkg/bundle"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

// EnvCheckRules names the directory holding the check rules in the sandbox.
const EnvCheckRules = "BLOOMERY_CHECK_RULES"

// ruleRef is a JobSpec verify.rules entry (ADR 0050).
type ruleRef struct {
	Pack   string `json:"pack"`
	Digest string `json:"digest"`
}

// prepareCheckRules downloads the task's check rules, checks each bundle
// against its digest and writes it to dir/<pack> with read-only files.
// The sandbox mounts dir read-only (checkRulesMount); dir is outside the
// workspace, so nothing the agent commits can change the rules.
func (x *execution) prepareCheckRules(ctx context.Context, dir string) error {
	if x.spec.Verify == nil || len(x.spec.Verify.Rules) == 0 {
		return nil
	}
	for _, ref := range x.spec.Verify.Rules {
		if !filepath.IsLocal(ref.Pack) || filepath.Base(ref.Pack) != ref.Pack {
			return fail("check_rules_failed", "check rules: invalid pack name %q", ref.Pack)
		}
		var data []byte
		if err := retryTransient(ctx, x.log, "fetch check rules of "+ref.Pack, func() error {
			resp, err := x.r.client.FetchCheckRules(ctx, connect.NewRequest(&bloomeryv1.FetchCheckRulesRequest{
				TaskId: x.spec.TaskID, LeaseId: x.lease.GetLeaseId(), Digest: ref.Digest}))
			if err != nil {
				return err
			}
			data = resp.Msg.GetBundle()
			return nil
		}); err != nil {
			return fail("check_rules_failed", "fetch check rules of pack %s: %v", ref.Pack, err)
		}
		b, err := bundle.Open(data, ref.Digest)
		if err != nil {
			return fail("check_rules_failed", "check rules of pack %s: %v", ref.Pack, err)
		}
		if err := writeReadOnly(filepath.Join(dir, ref.Pack), b.Files); err != nil {
			return fail("check_rules_failed", "check rules of pack %s: %v", ref.Pack, err)
		}
		x.system(ctx, "check rules of pack %s (%s): %d files", ref.Pack, ref.Digest, len(b.Files))
	}
	x.rulesDir = dir
	return nil
}

// writeReadOnly writes files under dir: 0444, or 0555 if executable.
// Directories stay writable by the runner so the task's cleanup can
// remove them; the sandbox sees them through a read-only mount.
func writeReadOnly(dir string, files []bundle.File) error {
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // rule files are meant to be read in the sandbox
			return err
		}
		mode := os.FileMode(0o444)
		if f.Mode&0o111 != 0 {
			mode = 0o555
		}
		if err := os.WriteFile(p, f.Data, mode); err != nil {
			return fmt.Errorf("write %s: %w", f.Path, err)
		}
	}
	return nil
}

// checkRulesMount is the read-only mount of the task's check rules, if any.
func (x *execution) checkRulesMount() (sandbox.Mount, bool) {
	if x.rulesDir == "" {
		return sandbox.Mount{}, false
	}
	return sandbox.Mount{Source: x.rulesDir, Target: api.CheckRulesMount, ReadOnly: true}, true
}
