# 0035 — CI results for the run's own commit

- Status: Accepted
- Date: 2026-12-12

## Context

A `wait` node pauses a run until CI reports (`ci.pipeline.succeeded`).
Providers already map webhooks to that signal: GitLab's Pipeline Hook and
GitHub's completed `check_suite` of the CI app. The server delivers the
signal to every running run on the webhook's branch. Using it on real
repositories shows three gaps:

1. **Stale results.** A run pushes its branch several times: after an
   agent, after each fix, after integrating stories. Each push starts CI.
   Signals are stored when they arrive, and a wait consumes any stored
   signal of its name. A success for an earlier commit can therefore let
   the run continue past a commit whose CI later fails.
2. **Several workflows on GitHub.** GitHub Actions creates one check suite
   per workflow run, so a commit with `test` and `lint` workflows sends two
   completed check suites. The first success satisfies the wait while the
   other workflow is still running or failing. On GitLab one pipeline
   covers the commit, so `ci.pipeline.*` means "the commit's CI" there;
   on GitHub it does not.
3. **Failures wait for the timeout.** A wait listens for one signal name.
   When CI fails, the run sits until `timeout`, or forever without one.

Engine constraints: reconcile is pure (no I/O), and signals may arrive
before the wait node starts, because CI often finishes while a test step
is still running.

## Decision

### The engine knows the run's head commit

Every task that pushes reports the branch head after it (`commit`), and
the branch it pushed. The engine reads both from task results. The run's
head commit is the commit of the most recently finished task that pushed
the run branch; before any, it is the run's base commit. It is exposed to
expressions as `run.commit`.

### CI signals count only for that commit

A signal whose name starts with `ci.` and whose payload has a `sha` is
matched by a wait node only when the sha equals the run's head commit.
Older results stay stored and unconsumed. A CI signal without a sha (sent
by hand with `bloomery run signal`) still matches, so a person can
override. A run without a commit (a workflow that never touches the
repository has no base commit) accepts any sha.

### A wait can fail on a signal

`failOn` lists signal names that fail the wait node: `failOn:
[ci.pipeline.failed]`. The same matching applies (the CI sha rule, then
`match`). The node fails with code `signal_failed`; the message names the
signal and, when the payload has one, the CI URL. Existing failure
handling then applies (the run fails, or a person retries the node).

### GitHub reports the commit's CI as a whole

With the default `ciApp: github-actions`, the provider maps completed
`workflow_run` events instead of check suites. For each one it lists the
commit's workflow runs (`GET /repos/{owner}/{repo}/actions/runs?head_sha=`)
and decides:

- a run that failed (`failure`, `timed_out`, `cancelled`,
  `action_required`, `startup_failure`) → `ci.pipeline.failed` at once;
- all runs completed, each `success`, `skipped` or `neutral` →
  `ci.pipeline.succeeded`;
- otherwise (some still running) → ignored; a later completion decides.

`ciWorkflows` (workflow names) narrows which workflows count, for
repositories whose other workflows should not gate a run. Other CI apps
(`ciApp` set to another slug) keep the check-suite mapping. The payload
keeps `{ref, sha, pipelineId, status}` and adds `name` and `url` of the
deciding workflow run. App installations need `actions: read`.

## Consequences

- A run continues only on a green CI for the commit it will propose.
- A failed CI fails the wait at once instead of at its timeout.
- Two workflows that finish together may both see the commit complete and
  send two signals; the second stays unconsumed.
- Each GitHub workflow completion costs one API call.
- GitHub Apps need one more permission (`actions: read`); installations
  made before must accept it.
- Not covered: CI outside the SCM (Jenkins, Buildkite). They can call the
  signal API; a generic inbound CI webhook stays on the backlog.

## Alternatives considered

- **Accept only signals that arrive after the wait starts.** Simple, but
  a fast CI that finishes during the test step is lost and the run waits
  until its timeout.
- **Ask the SCM for the branch head when a signal arrives.** A result for
  an earlier commit that arrives before the next push still looks current,
  and the engine cannot call the SCM during reconcile.
- **One signal per GitHub workflow, matched in the workflow
  (`match: signal.payload.name == 'test'`).** It moves GitHub's model into
  every workflow and needs one wait per required workflow; workflows would
  no longer be portable between GitHub and GitLab.
