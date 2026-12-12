# 0053 — A reference pack for consistent delivery

- Status: Accepted
- Date: 2026-12-12

## Context

Several agents building the stories of one feature in parallel each pass
their own checks, yet the result drifts: two stories write the same
helper, one bypasses the shared type the other uses, a third follows
another error-handling style. Bloomery now has the pieces to prevent
that: foreach children start from the run branch head, so a step before
them can lay down shared code (internal/engine/reconcile_jobspec.go,
runner/workspace.go); merged stories are checked and conflicts repaired
(ADR 0045, ADR 0047); check files can be protected (ADR 0040) or shipped
read-only in a pack (ADR 0050); skills can be required by policy; lessons
reach every run (ADR 0052). Only an empty `speckit-lite` placeholder
showed how to put them together.

Teams that run several coding agents on one change converge on the same
shape: agree on a plan and the shared interfaces first, build the shared
foundation before fanning out, keep each worker inside its slice, and
merge and clean up centrally (for example the planner/worker split in
[Anthropic's multi-agent research system](https://www.anthropic.com/research/multi-agent-research-system)).
Copy-paste detection such as [jscpd](https://github.com/kucherenko/jscpd)
is the usual mechanical check for duplication across a code base.

## Decision

Ship `examples/packs/consistent-delivery`, tested end to end with the mock
agent, as the reference for this pattern:

1. **`deliver-feature`:** design (agent writes `docs/design.md` with
   Context, Shared pieces and Stories, and lists the stories as outputs)
   → design review by the Architect role → foundation (an agent builds
   only the shared pieces) → stories (foreach, up to three in parallel,
   each from the foundation's commit; merged one at a time with
   `onConflict: agentFix`) → consolidate (an agent merges what the
   stories duplicated, without changing behaviour) → wait for CI → review
   by the Reviewer role → pull request.
2. **`architecture-health`:** an agent measures duplication, file and
   module size and dependency cycles, writes
   `docs/architecture-health.md` and makes at most three small clean-ups;
   an Architect approves the pull request. The project schedules it
   (`spec.schedules`, weekly in the example); a pack cannot schedule
   itself because schedules run as the person who applied the project
   (ADR 0036).
3. **Policy, mandatory for projects using the pack:** `verify.required`,
   `verify.requiredChecks: [test, lint, duplication]` (a project that
   lacks one of these commands fails its tasks with `check_missing`),
   `verify.afterIntegrate` and `skills.required: [reuse-first]`.
4. **Check rules** (`rules/`, pinned by digest): a jscpd configuration
   (at most 3% duplicated lines) and `file-size.sh`, a POSIX script that
   fails on tracked source files over 800 lines, skipping generated and
   vendored code. The project's verify commands call them from
   `$BLOOMERY_CHECK_RULES/consistent-delivery`.
5. **Skill `reuse-first`:** instructions only (risk tier 0): read the
   design's shared pieces, search before writing, extend rather than copy,
   follow the surrounding patterns, never loosen checks.
6. **Tests:** the rules' bundle digest must equal the one the pack pins,
   `file-size.sh` is run on a scratch repository, and an integration test
   pushes the rules and the skill, applies the pack and example project,
   and runs both workflows through their reviews to pull requests,
   checking the verify reports of every agent task and the merged stories.

## Alternatives

- **A new node type for consolidation or a built-in duplicate detector.**
  An agent node with a prompt and a required check does the job, and the
  detector is the project's choice (jscpd, PMD CPD, a linter rule).
- **Gate on new clones only.** jscpd 5 can compare with the base branch;
  it needs the base fetched in the sandbox and a recent jscpd, so the
  rules README describes it as an option rather than the default.
- **A shared board between parallel stories.** Not built: it is a new
  channel between sandboxes (see BACKLOG).

## Consequences

- A project adopts the method with one entry in `spec.packs`, a `coder`
  profile that loads `reuse-first`, three verify commands and a container
  sandbox (the process sandbox refuses read-only rule mounts).
- `deliver-feature` overwrites `docs/design.md` per feature; a project
  that wants a design history keeps it in the pull request or overrides
  the workflow.
- The CI step needs SCM webhooks; without them the run waits until its
  four-hour timeout, or someone sends `bloomery run signal`.
