# 0045 — Verify the integrated branch

- Status: Accepted
- Date: 2026-12-12

## Context

A foreach node runs one child per item, each on its own branch, then an
`integrate` task merges the branches into the run branch and pushes it
(DESIGN §18.1). Each child may pass `verify` on its own, yet the merged
result is never built or tested: two stories that each pass can break
together (a renamed function used by the other, two migrations with the
same number, a duplicate route). The first place that notices is CI on
the merge request, after the run has moved on.

How others gate merged results:

- **GitHub merge queue** builds a temporary branch with the latest base
  and the queued pull requests, runs the required checks on that commit,
  and merges only if they pass; a failure removes the pull request from
  the queue.
- **GitLab merged results pipelines and merge trains** run the pipeline
  on the commit the merge would produce, not on the source branch, for
  the same reason.
- Both rest on the "not rocket science rule": the branch only ever
  receives a commit that passed the checks as that exact commit.

## Decision

- `integrate.verify: true` on a foreach node runs the project's checks
  on the merged commit before it is pushed. Policy `verify.afterIntegrate`
  (`stickyTrue`) lets an organization or unit require it for every
  foreach.
- The checks are the same as an agent node's: build, test, contract (no
  artifacts here, so skipped), then `verify.requiredChecks`, with the
  project's `verify.commands`. A required check without a command fails
  the task, as it does for an agent.
- The integrate task then needs a sandbox. It uses the foreach template's
  `sandbox` and `dataPlan` (where the children ran), the foreach's
  effective policy (its Node layer included) for isolation and egress,
  and the same placement as the children.
- On a failure nothing is pushed: the task fails with
  `integrate_verify_failed` naming the failed checks, the foreach node
  and the run fail, and the verify report is uploaded and summarised in
  the task attestation (`verify.passed: false`) like an agent's. On
  success the report is attested with `passed: true` and the merged
  commit is pushed.
- There is no fix round: no agent runs in an integrate task. `agentFix`
  (a separate P1) will add one for merge conflicts and may reuse it.

## Consequences

- A run branch that a foreach integrated with verify on has passed the
  checks as the commit that is pushed, and the attestation says so.
- The integrate task costs a sandbox, its setup and the checks' time;
  it stays off unless the workflow or policy asks for it.
- A re-leased integrate task that already pushed is recognised by its
  trailers and reused: a pushed commit was verified, so it is not checked
  again.
