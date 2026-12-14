package runner

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// freshDir is the work tree of the fresh verify, next to the task's
// workspace under its root.
const freshDir = "fresh"

// destroy removes sb, and with it what the data plan provisioned and every
// process still running in it.
func (x *execution) destroy(ctx context.Context, sb sandbox.Sandbox) error {
	err := sb.Destroy(context.WithoutCancel(ctx))
	if err != nil {
		x.log.WarnContext(ctx, "destroy sandbox", "task_id", x.spec.TaskID, "error", err)
	}
	return err
}

// freshVerifyNeeded: an agent task whose checks passed in its own sandbox
// (or that has none), under a JobSpec that wants them confirmed in a
// fresh one (ADR 0051) or that has holdout checks (ADR 0058).
func (x *execution) freshVerifyNeeded() bool {
	v := x.spec.Verify
	if x.spec.Kind != kindAgent || v == nil || (x.report != nil && x.report.Result != statusPassed) {
		return false
	}
	return x.freshChecksWanted() || len(v.Holdouts) > 0
}

// freshChecksWanted: the project's checks run again in the fresh sandbox.
func (x *execution) freshChecksWanted() bool {
	v := x.spec.Verify
	return v.Enabled && v.FreshSandbox && x.report != nil
}

// freshVerify checks commit in a sandbox the agent never used: the
// project's checks again (ADR 0051), then the holdout checks, whose
// bundles are fetched only now (ADR 0058). A failure fails the task; there
// is no fix round, since the agent's own sandbox passed and the holdout
// checks are not the agent's to see.
func (x *execution) freshVerify(ctx context.Context, ws *workspace, commit string) error {
	v := x.spec.Verify
	if len(v.Holdouts) > 0 {
		if err := x.prepareHoldouts(ctx, filepath.Join(filepath.Dir(ws.Dir), holdoutDir)); err != nil {
			return err
		}
	}
	var failedChecks string
	var failedHoldouts []string
	err := x.inFreshSandbox(ctx, ws, commit, func(sb sandbox.Sandbox) error {
		var err error
		if x.freshChecksWanted() {
			if failedChecks, err = x.recheck(ctx, sb); err != nil || failedChecks != "" {
				return err
			}
		}
		failedHoldouts, err = x.runHoldouts(ctx, sb)
		return err
	})
	switch {
	case err != nil:
		return err
	case failedChecks != "":
		return fail("verify_failed", "checks passed in the agent's sandbox but fail on %s in a fresh one: %s; "+
			"look for files the commit leaves out (ignored or untracked) or state the agent left behind", shortSHA(commit), failedChecks)
	case len(failedHoldouts) > 0:
		return fail("holdout_failed", "the holdout checks of pack %s fail on %s; nothing was pushed. Their output is withheld "+
			"so that no agent fits the code to them: the pack's owners can run them on the commit", strings.Join(failedHoldouts, ", "), shortSHA(commit))
	}
	if x.freshChecksWanted() {
		x.system(ctx, "verify passed again in a fresh sandbox")
	}
	return nil
}

// freshChecks runs the checks on commit in a fresh sandbox (an integrate
// task's merged commit, ADR 0051). It returns the failed checks, empty
// when all passed.
func (x *execution) freshChecks(ctx context.Context, ws *workspace, commit string) (string, error) {
	var failed string
	err := x.inFreshSandbox(ctx, ws, commit, func(sb sandbox.Sandbox) error {
		var err error
		failed, err = x.recheck(ctx, sb)
		return err
	})
	return failed, err
}

// inFreshSandbox calls fn with a sandbox the agent never used: a new work
// tree with only the commit's files, a new sandbox without the MCP
// gateway, the template's setup and the data plan again.
func (x *execution) inFreshSandbox(ctx context.Context, ws *workspace, commit string, fn func(sandbox.Sandbox) error) (err error) {
	ctx, end := startSpan(ctx, "verify.fresh", attribute.String("bloomery.commit", commit))
	defer func() { end(err) }()
	x.system(ctx, "checking %s in a fresh sandbox", shortSHA(commit))
	dir := filepath.Join(filepath.Dir(ws.Dir), freshDir)
	if err := ws.checkout(ctx, commit, dir); err != nil {
		return fail("workspace_failed", "check out %s for the fresh verify: %v", commit, err)
	}
	sb, err := x.sandbox(ctx, dir, false)
	if err != nil {
		return fail("sandbox_failed", "fresh verify: %v", err)
	}
	defer func() { _ = x.destroy(ctx, sb) }()
	if err := x.provisionData(ctx, sb); err != nil {
		return err
	}
	if err := x.setup(ctx, sb); err != nil {
		return err
	}
	return fn(sb)
}

// recheck runs the checks in sb; their result replaces the report, so the
// attestation covers this run. It returns the failed checks.
func (x *execution) recheck(ctx context.Context, sb sandbox.Sandbox) (string, error) {
	checks, err := x.runChecks(ctx, sb, x.spec.Verify)
	if err != nil {
		return "", err
	}
	rounds := 0
	if x.report != nil {
		rounds = x.report.FixRounds
	}
	x.report = &verifyReport{Result: statusPassed, FixRounds: rounds, Checks: checks, FreshSandbox: true}
	if slices.ContainsFunc(checks, func(c checkResult) bool { return c.Status == statusFailed }) {
		x.report.Result = statusFailed
		return failedNames(checks), nil
	}
	return "", nil
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
