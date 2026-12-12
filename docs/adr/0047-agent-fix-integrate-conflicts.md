# 0047 — An agent resolves integrate conflicts

- Status: Accepted
- Date: 2026-12-12

## Context

A foreach merges its children's branches into the run branch one by one
(DESIGN §18.1). Parallel stories conflict whenever two of them touch a
shared file: routes, wiring, enums, a changelog, a lockfile. The only
behaviour so far is `integrate.onConflict: fail`, which ends the run on
the first conflict, and DESIGN has promised `agentFix` since v0.1.

Other tools: GitHub's Copilot coding agent resolves a pull request's
conflicts in its own environment, checks that build and tests still
pass, then pushes. CodeRabbit commits a merge commit only when it could
resolve every file. GitLab's proposed conflict resolver asks a person to
approve a plan first. The common shape: the agent works in a sandbox, the
result is checked, and nothing partial is pushed.

## Decision

- `integrate.onConflict: agentFix` is accepted when the foreach template
  is an `agent` node; its agent profile resolves the conflicts, under the
  foreach's effective policy (harness, model, tools, skills and MCP
  allowlists, budget, isolation and egress), in a sandbox built from the
  template's `sandbox` and `dataPlan`. Admission refuses it on any other
  template.
- The engine puts an `agent` section with a fixed prompt
  (`engine.ConflictFixPrompt`) in the integrate task's JobSpec, so the
  prompt is covered by the JobSpec digest; the task asks for a runner
  with that harness, and the lease issues a model key capped by the
  foreach's remaining budget like any agent task. With that budget spent
  the runner runs no agent and the conflict fails the task as under
  `fail`: a foreach cannot wait in `blocked` halfway through integrating.
- On a conflict the runner leaves the merge in progress and runs the
  agent once on that merge, telling it which branch and which files
  conflict. The sandbox mounts only the work tree; the git directory stays
  outside. Bounded: at most one agent session per merged branch, each
  under the profile's `maxTurns`, and no fix rounds.
- After the agent, outside the sandbox, the runner requires:
  - no conflict markers left in the conflicting files;
  - no protected path among the files the agent changed (always `fail`:
    a merge has no review step);
  - a clean secret scan of the files the agent changed.
  Then it commits the merge with the task trailers. Any failure fails the
  task with `merge_conflict` and pushes nothing.
- With `integrate.verify` on (ADR 0045) the checks run once, on the final
  merged commit, in the same sandbox.
- The result's `outputs.resolved` lists `{branch, files}` per resolved
  merge, and the task attestation carries the same list as
  `conflictsResolved`, with the harness, model and usage of the agent.

## Consequences

- Runs with parallel stories survive the common shared-file conflicts,
  and the evidence shows which merges an agent resolved.
- An integrate task with `agentFix` needs a runner with the template's
  harness and costs model tokens only when a conflict happens.
- Resolving with a different profile than the template's, and sending a
  failed resolution back to the agent, are left out until needed.
