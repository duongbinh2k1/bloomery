# 0051 — Verify in a fresh sandbox

- Status: Accepted
- Date: 2026-12-12

## Context

The runner runs a task's checks in the sandbox the agent worked in
(DESIGN §17.1). That is what makes the fix loop fast, but it means a
passing report shows the checks passed in an environment the agent could
change (security review, gap 5): a file the commit leaves out because it
is ignored or untracked, a cache or generated file the agent wrote, a
process it left running, a tool it installed with its MCP access. The
commit that is pushed is not what was checked.

Build systems that care about this check the artifact in a clean
environment from the recorded source rather than in the developer's
working copy: SLSA's build requirements ask for an isolated, ephemeral
build environment so that nothing from a previous step can influence the
result ([SLSA build levels](https://slsa.dev/spec/v1.0/levels)), and CI
systems start each job from a fresh checkout for the same reason.
Independent CI remains Bloomery's source of truth (§17.2), but the
runner's report is what the task attestation covers.

## Decision

1. **Policy.** `verify.freshSandbox` (bool, `stickyTrue`) turns it on; an
   organization or unit can make it mandatory. The JobSpec's verify
   section then carries `freshSandbox: true`. Off by default: it costs a
   second sandbox, setup and data plan per task.
2. **Agent tasks.** Once the fix loop has passed, the secret scan is clean
   and protected paths are settled, the runner commits locally, destroys
   the agent's sandbox (and what its data plan provisioned), and checks
   the commit again:
   - a new work tree of the commit (`git worktree add --detach`): only the
     committed files, nothing ignored or untracked;
   - a new sandbox from the same template, with the check rules (ADR 0050)
     and the JobSpec's egress, but not the MCP gateway, since no agent
     runs in it;
   - the template's setup and the data plan again;
   - every check, as in a fix round.
   Only if they pass is the commit pushed. The fresh run's results become
   the verify report (`freshSandbox: true`, the fix loop's `fixRounds`),
   and the task attestation's `verifyReport` carries `freshSandbox: true`.
3. **Failure.** If the checks fail in the fresh sandbox, the task fails
   with `verify_failed`, its report is kept, and nothing is pushed. There
   is no fix round: the agent's sandbox passed, so what differs is outside
   the commit, and an agent told "it works for you but not here" would
   have to guess. The message says what to look for; the run's retry and
   failure handling apply as for any failed task.
4. **Integrate tasks.** The merged commit is already checked in its own
   sandbox (ADR 0045). With `freshSandbox`, if an agent resolved a
   conflict in that sandbox (ADR 0047), it is closed and the merged commit
   is checked in a new one the same way; if no agent ran, the sandbox is
   already untouched and is used as before.
5. **Time.** `task.timeoutMinutes` bounds the task's sandboxes together:
   each new sandbox gets what is left, and a task with no time left fails
   instead of starting one.

## Alternatives

- **Checks only in the fresh sandbox.** The agent would lose the fast
  feedback of the fix loop, and every round would pay for a new sandbox.
- **Resume the agent on a fresh failure.** Possible later, with a summary
  of what differs; without one the agent would be guessing, and the
  extra rounds would cost the same second setup each time.
- **Always on.** The cost (one more setup per task) is real for slow
  templates, and dev runs on the process sandbox gain little. Policy lets
  an organization require it where the evidence matters.

## Consequences

- A passing report under this policy means the checks passed on exactly
  the pushed commit in a sandbox the agent never used. Security review gap
  5 is closed for organizations that require it.
- A task takes one more sandbox setup; dependency caches and baked
  templates (§13.4) keep that short.
- Tests that depend on state outside the repository (a database seeded by
  hand, a generated file that is ignored) fail under this policy; that is
  the point, and the message names the likely cause.
- The task predicate's `verifyReport` gains `freshSandbox` (DESIGN §19.2).
