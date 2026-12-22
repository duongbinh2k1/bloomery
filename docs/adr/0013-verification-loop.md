# 0013 — Verification loop details

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §17.1 sketches the runner's self-fix loop but leaves open how the agent
is resumed, which checks run when the project has no command for them, where
the report goes, and when protected paths are checked.

## Decision
- `Harness.Resume` takes a `RunRequest` (not a bare string): the next message
  is `req.Prompt`; env and output writers apply as in `Run`. The mock harness
  supports resume: round k applies the node's `fixes[k-1]`.
- Check order is `build`, `test`, `contract`, then any other
  `verify.requiredChecks`. A check runs the project's `verify.commands[name]`
  in the sandbox; `contract` is runner code (existence, `requiredHeadings`,
  JSON Schema for `.json`/`.yaml`/`.yml`). A standard check without a command
  (or `contract` without `produces`) is `skipped`; a *required* check without
  a command fails the task with `check_missing` (a configuration error, not
  something the agent can fix).
- Every check runs every round, even after one fails, so the agent sees all
  problems at once. The resume message lists the failed checks with the last
  2 KiB of each output, capped at 8 KiB.
- `verify-report.json` (`result`, `fixRounds`, `checks[{name, status,
  durationMs, exitCode, output}]`) is never written into the workspace. The
  runner uploads it as artifact `verify-report` at `.bloomery/verify-report.json`,
  for failed tasks too. Logs stay in the task log stream (no `logRef`).
- `verify.protectedPaths` is in the JobSpec whether or not verify is on, and is
  checked after every agent round against `git status` of the workspace
  (untracked files included). A hit fails with `protected_path_modified` at
  once, with no fix round. Without a way to list changes the runner fails
  closed.
- Failure codes: `verify_failed` (checks still failing after `maxFixRounds`, or
  the harness cannot resume), `check_missing`, `protected_path_modified`.
- `RunService.ListArtifacts` and `GetArtifact` (content up to 8 MiB) expose
  artifacts, including the report, to anyone who may read the run.

## Consequences
- `bloomery demo` shows `fixRounds = 1` from the uploaded report.
- Not yet: a policy that allows protected-path edits, stopping the loop when the
  budget runs out (M6), and validating outputs against `outputsSchema`
  (done since, see ADR 0074's update).

## Alternatives considered
- Writing the report into the workspace: it would be committed or need another
  exclusion, and a failed task has no commit to carry it.
- Stopping at the first failed check: cheaper per round, but costs more rounds.
- Checking protected paths only at the end: a later round could hide an earlier
  edit by reverting it, and the agent would have spent rounds on a doomed task.
