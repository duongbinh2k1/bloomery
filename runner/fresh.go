package runner

import (
	"context"
	"path/filepath"
	"slices"

	"go.opentelemetry.io/otel/attribute"

	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

// freshDir is the work tree of the fresh verify, next to the task's
// workspace under its root.
const freshDir = "fresh"

// destroy removes sb, and with it what the data plan provisioned.
func (x *execution) destroy(ctx context.Context, sb sandbox.Sandbox) {
	if err := sb.Destroy(context.WithoutCancel(ctx)); err != nil {
		x.log.WarnContext(ctx, "destroy sandbox", "error", err)
	}
}

// freshVerifyNeeded: an agent task whose checks passed in its own sandbox,
// under a JobSpec that wants them confirmed in a fresh one (ADR 0051).
func (x *execution) freshVerifyNeeded() bool {
	v := x.spec.Verify
	return x.spec.Kind == kindAgent && v != nil && v.Enabled && v.FreshSandbox &&
		x.report != nil && x.report.Result == statusPassed
}

// freshVerify runs the checks once more on commit in a sandbox the agent
// never used (freshChecks). A failure fails the task; there is no fix
// round, since the agent's own sandbox passed and the difference is
// something outside the commit.
func (x *execution) freshVerify(ctx context.Context, ws *workspace, commit string) error {
	failed, err := x.freshChecks(ctx, ws, commit)
	if err != nil {
		return err
	}
	if failed != "" {
		return fail("verify_failed", "checks passed in the agent's sandbox but fail on %s in a fresh one: %s; "+
			"look for files the commit leaves out (ignored or untracked) or state the agent left behind", shortSHA(commit), failed)
	}
	x.system(ctx, "verify passed again in a fresh sandbox")
	return nil
}

// freshChecks runs the checks on commit in a sandbox the agent never used:
// a new work tree with only the commit's files, a new sandbox without the
// MCP gateway, the template's setup and the data plan again. Its result
// replaces the report, so the attestation covers this run. It returns the
// failed checks, empty when all passed.
func (x *execution) freshChecks(ctx context.Context, ws *workspace, commit string) (string, error) {
	ctx, end := startSpan(ctx, "verify.fresh", attribute.String("bloomery.commit", commit))
	failed, err := x.freshChecksIn(ctx, ws, commit)
	end(err)
	return failed, err
}

func (x *execution) freshChecksIn(ctx context.Context, ws *workspace, commit string) (string, error) {
	x.system(ctx, "checking %s in a fresh sandbox", shortSHA(commit))
	dir := filepath.Join(filepath.Dir(ws.Dir), freshDir)
	if err := ws.checkout(ctx, commit, dir); err != nil {
		return "", fail("workspace_failed", "check out %s for the fresh verify: %v", commit, err)
	}
	sb, err := x.sandbox(ctx, dir, false)
	if err != nil {
		return "", fail("sandbox_failed", "fresh verify: %v", err)
	}
	defer x.destroy(ctx, sb)
	if err := x.provisionData(ctx, sb); err != nil {
		return "", err
	}
	if err := x.setup(ctx, sb); err != nil {
		return "", err
	}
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
