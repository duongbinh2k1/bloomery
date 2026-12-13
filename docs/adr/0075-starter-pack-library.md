# 0075 — The starter pack library: three packs by what a project supplies

- Status: Accepted
- Date: 2026-12-13
- Amends: DESIGN §6.3 (the starter packs in `examples/starters/`)

## Context

The starter pack (ADR 0031) ships `fix-issue` and `upgrade-deps`, both run
with a real agent (ADR 0073). The backlog asks for the rest of the common
work: raise test coverage, fix a scanner finding, review a merge request,
refresh documentation, migrate a framework. Each needs a home and a design
built from existing primitives only.

Two facts about packs shape where they go:

- **A pack's policy layer applies to every run of a project that adopts
  it**, not only to the pack's own workflows (`internal/resource/layers.go`
  adds a `pack/<name>` layer per entry of `spec.packs`). A rule for one
  workflow, such as "this agent has no shell", cannot live in the pack
  layer without binding `fix-issue` too.
- **Adopting a pack is accepting a contract.** A pack names an agent
  profile, roles and checks that the project must define. A missing
  profile refuses the run; a required check without a command fails the
  agent task with `check_missing`, after the agent has already been paid
  for.

The new workflows differ in that contract. Coverage and scanner fixes need
project commands for `coverage` and `scan` (a non-standard check runs only
when a node requires it through `verify.requiredChecks`, `runner/verify.go`).
Reviewing a merge request needs only a Reviewer and writes nothing. Docs
refresh and migration need what `fix-issue` already needs.

## Decision

### Three packs

| Pack | Workflows | The project supplies |
|---|---|---|
| `starter` 1.1.0 (`starter-pack.yaml`) | `fix-issue`, `upgrade-deps`, `refresh-docs`, `migrate-framework` | `coder` profile, Author and Reviewer, `verify.commands` (test) |
| `starter-quality` 1.0.0 (`quality-pack.yaml`) | `raise-test-coverage`, `fix-scanner-finding` | the above plus `verify.commands.coverage` and `verify.commands.scan` |
| `starter-review` 1.0.1 (`review-pack.yaml`) | `review-mr` | `coder` profile, Reviewer, an SCM that takes comments |

A project lists the packs whose contract it meets. Adding `starter-quality`
says "we have a coverage bar and a scanner"; a project without them never
sees workflows that would fail on `check_missing`. One pack per workflow
would repeat the roles seven times for no gain; one pack for all would
offer workflows a project cannot run.

Workflow-specific rules live in the **workflow and node layers**, never in
the pack layer. The pack layer keeps only `defaults: {verify:
{maxFixRounds: 3}}` in `starter`, as before.

### The workflows

- **`refresh-docs`** (input `scope`): one agent node with verify; node
  policy `verify.protectedPaths` lists source, build, dependency and CI
  globs (`**/*.go`, `**/*.py`, …, `**/go.mod`, `**/package.json`,
  `**/.github/**`), so an edit outside documentation fails the task
  (DESIGN §17.1). Review, pull request.
- **`migrate-framework`** (inputs `from`, `to`, `details`): `plan` writes
  `docs/migration-plan.md` (Scope, Steps, Behaviour changes, Risks) and the
  steps as outputs (`outputsSchema`, 1 to 20 steps), under the same
  protected paths so nothing changes before approval; `approve-plan` (a
  Reviewer, rejection returns to `plan` with feedback); `migrate` carries
  out the plan with verify and marks the steps done; review; pull request.
  One build node rather than a `foreach` over steps: foreach children start
  from the same commit and merge at the end, while migration steps build on
  each other.
- **`raise-test-coverage`** (inputs `target`, `notes`): the agent node
  requires the `coverage` check (`verify.requiredChecks`), so the fix loop
  runs until the project's bar is met. The bar is the project's command,
  not an input: verify commands come from the JobSpec, out of the agent's
  reach, and a workflow input cannot reach them. "Tests only" cannot be a
  protected path (globs cannot say "every `.go` file except `_test.go`"),
  so a gate reads what the task really changed (`changes`, ADR 0046) and
  sends anything that is not a test file by common conventions (`_test.go`,
  `test_*.py`, `tests/`, `__tests__/`, `*.test.ts`, `*Test.java`, …), or a
  truncated list, to `scope-review` instead of `review`.
- **`fix-scanner-finding`** (inputs `finding`, `title`; an issue labelled
  `bloomery-finding` starts it): the agent node requires the `scan` check,
  so the project's scanner must stop reporting; node policy protects
  scanner settings and suppression lists (`.semgrepignore`, `.trivyignore`,
  `.golangci.yml`, `.github/**`, …), and the prompt forbids suppression
  comments, which the reviewer sees in the diff.
- **`review-mr`** (inputs `mergeRequest`, `diff`, `title`, `description`):
  the agent gets `Read`, `Glob`, `Grep` and `Write` (node `defaults` for
  `agent.allowedTools`, clamped by any mandatory list above) and protected
  source and build globs, and writes `verdict`, `summary`, `findings`
  (severity, path, line, title, detail) and `comment` (Markdown) under an
  `outputsSchema`. A Reviewer confirms (the same person may ask and
  confirm; rejecting reruns the agent with the comment), then
  `scm.comment` posts `comment` and the verdict on the merge request. No
  branch is pushed and no merge request opened.

Lists that append are set under `mandatory` in node layers (`superset`
fields only tighten, so they never conflict with a layer above);
`agent.allowedTools` is a `subset` field, so it goes under `defaults` and
is clamped rather than rejected when an organization's list is narrower.

### Run for real

Each workflow ran end to end with Claude Code on DeepSeek behind LiteLLM on
the fixture projects in `examples/real-run/starters` (numbers in its
README and the packs guide).

## Consequences

- An adopting project lists up to three packs; the example project
  (`examples/starters/my-project.yaml`) lists all three with the verify
  commands commented.
- `review-mr` takes the diff as an input because the sandbox has no git
  history and no SCM credentials: a tracker or CI job that starts the run
  has to pass `git diff`, `gh pr diff` or `glab mr diff`. Reviewing a merge
  request whose source branch the sandbox checks out would need runs that
  start from another ref, which the core does not have.
- Protected-path globs used to be matched against every changed path,
  including the harness state directory: `**/*.md` matched the `CLAUDE.md`
  the `claude-code` harness writes under `.bloomery/harness/` (ADR 0055).
  Since 2026-12-13 the runner skips everything it never commits (the
  harness state directory, `outputs.json`, `knowledge.md`, `lessons.json`;
  one list in `runner/workspace.go` serves both staging and the check), so
  `review-mr` (1.0.1) protects `**`: the review changes no file.
- The coverage threshold is per project, not per run. A team that wants a
  higher bar for one package writes that into its `coverage` command.
