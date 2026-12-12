# Keeping many agents consistent

Give one feature to several agents working in parallel and each can pass
its own checks while the whole drifts. Two stories write the same helper.
One uses the shared money type and the other invents its own. A third
handles errors in a style nobody else uses. And an agent told to "make
the checks pass" may get there by loosening the checks.

Bloomery does not ask agents to stay consistent and hope. It gives them
the same starting point and the same instructions, holds them to checks
they cannot change, checks the merged result, and reviews the code base
over time. This page shows each mechanism and where it is set. The
[consistent-delivery pack](packs.md#the-consistent-delivery-pack) puts
them all together.

| Drift | What prevents it | Where |
|---|---|---|
| Two stories write the same helper | A foundation step builds the shared pieces first; every story starts from it | Workflow shape |
| Agents ignore what exists | A required skill tells every agent to reuse before writing | `skills.required` |
| A mistake one run made comes back | Approved lessons reach every agent | `knowledge.required` |
| An agent loosens a check | Check files are protected or shipped read-only in a pack | `verify.protectedPaths`, `Pack.spec.checkRules` |
| An agent fits the code to the tests it sees | Holdout checks the agent never sees run on its commit | `Pack.spec.holdout` |
| A check passes only in the agent's sandbox | Checks run again on the commit in a fresh sandbox | `verify.freshSandbox` |
| Stories pass alone and break together | Checks run on the merged commit | `verify.afterIntegrate` |
| Copies survive the merge | A consolidation step, and a duplication check every task must pass | Workflow shape, `verify.requiredChecks` |
| The code base decays between features | A scheduled architecture review | `Project.spec.schedules` |

## The same starting point

A foreach child starts from the run branch as it is when the foreach
starts, so whatever a step before it committed is in every story's
workspace. Put the decisions that stories must share in that step:

```yaml
design:      {type: agent, agent: coder, produces: [design], next: design-review, prompt: "..."}
design-review: {type: human, approvers: {role: Architect, count: 1}, next: foundation}
foundation:
  type: agent
  agent: coder
  prompt: Build only the shared pieces listed in docs/design.md, with tests.
  next: stories
stories:
  type: foreach
  items: "nodes['design'].outputs.stories"
  maxParallel: 3
  template: {type: agent, agent: coder, prompt: "Build story ${{ item.id }} with the shared pieces."}
  integrate: {onConflict: agentFix}
  next: consolidate
```

- The **design** names the shared interfaces, types and helpers and splits
  the work into stories that do not depend on each other. A person
  approves it before any code is written.
- The **foundation** builds only the shared pieces. The stories cannot
  disagree about them, because they already exist.
- Stories run in parallel but merge **one at a time**; an agent repairs
  conflicts (see [Resolving merge conflicts](workflows.md#resolving-merge-conflicts)).

Bloomery has no channel for parallel agents to talk to each other while
they work. That is deliberate: a board one sandbox writes and another
reads would let one agent's output steer another, and results would
depend on timing. What stories share goes through the run branch, where
it is committed, reviewed and checked.

## The same instructions

**AGENTS.md.** Guidance that belongs to the repository (how to build it,
its layout, its conventions) goes in its `AGENTS.md`, which travels with
the code and is in every agent's workspace. With the `claude-code`
harness the agent reads it whatever the Claude Code version, unless the
repository has its own `CLAUDE.md`; then Claude Code reads that instead,
so import the shared file there with a line `@AGENTS.md`. With a `cli`
profile it depends on the agent: see the notes in `examples/harnesses/`
(ADR 0055).

**Skills.** Policy `skills.required` makes every agent profile used below
a scope load the named skills; a run whose profile lacks one fails when
its task is created. A skill such as `reuse-first` (in the
consistent-delivery pack) tells the agent to read the design's shared
pieces, search before writing, extend instead of copying, and follow the
surrounding code's patterns. Skills are pinned by digest and reviewed
like code ([Skills and MCP](skills.md)).

**Lessons.** When a review finds a mistake, the agent that made it can
propose a lesson, and a person approves it. Policy `knowledge.required`
gives every agent task the approved lessons of the named sources, whole,
before its own queries, so the next agent reads them without having to
search ([Lessons](workflows.md#lessons)). Keep lessons short and reject
outdated ones: the agent reads at most 32 KiB of them.

## The same checks, out of reach

**Required checks.** `verify.requiredChecks` lists the checks every agent
task must pass, such as `test`, `lint` and `duplication`. A project that
has no command for one fails its tasks with `check_missing`, so a project
cannot drop a check by leaving it out. With `verify.required`, the checks
run after every agent task, and a failure goes back to the agent, up to
`verify.maxFixRounds` times.

**Check files the agent cannot change.** Lint configurations,
architecture tests and duplication thresholds normally live in the
repository the agent edits. Two ways keep them out of its reach:

- `verify.protectedPaths` (policy, merged across layers): a change to one
  of these files fails the task, or with `onProtectedChange: review`
  waits for every role in `protectedReviewRoles` to approve it
  ([Protected files](workflows.md#protected-files)).
- `Pack.spec.checkRules`: the rule files ship in the pack, pinned by
  digest, and are mounted read-only outside the workspace
  ([Check rules](packs.md#check-rules)). The agent can read them and
  never commits them.

**A sandbox the agent never used.** The fix loop runs checks where the
agent worked, so a file left out of the commit or a tool it changed can
make them pass. `verify.freshSandbox` runs every check again on the
commit in a new sandbox before it is pushed, and that run is the report
the task signs ([Checking again in a fresh sandbox](workflows.md#checking-again-in-a-fresh-sandbox)).

## The merged result

- `verify.afterIntegrate` (or `integrate.verify` on a foreach) runs the
  checks on the merged commit before the run branch is pushed
  ([Checking a foreach's merged result](workflows.md#checking-a-foreach-s-merged-result)).
- A **consolidation** step after the stories asks an agent to read what
  they added as a whole and merge what was written twice, without
  changing behaviour. The duplication check holds it to account.
- A `wait` node on `ci.pipeline.succeeded` makes the repository's own CI
  the final word ([Waiting for CI](workflows.md#waiting-for-ci)), and a
  person reviews the pull request.

## Over time

Even consistent features add up. A scheduled workflow, such as the
pack's `architecture-health`, can report duplication, large files and
dependency cycles every week and propose small clean-ups for an
architect to approve ([Running on a schedule](workflows.md#running-on-a-schedule)).

## A policy to start from

Set this at the organization or at the unit that builds with agents,
then let projects add their own commands:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: consistency, scope: unit/dev}
spec:
  mandatory:
    verify:
      required: true
      requiredChecks: [test, lint]
      afterIntegrate: true
      freshSandbox: true
      protectedPaths: [.golangci.yml, "**/arch_test.go", .github/workflows/**]
      protectedReviewRoles: [SA]
    skills: {required: [reuse-first]}
    knowledge: {required: [lessons]}
  defaults:
    verify: {onProtectedChange: review, maxFixRounds: 3}
```

- `reuse-first` must be a pushed and approved Skill visible from every
  project below, and each agent profile must list it.
- `lessons` must be a KnowledgeSource with the `lessons` connector that
  every project below can read (one at the unit works), or their agent
  tasks fail when the runner fetches it.
- Check with `bloomery policy explain --project <name>` which layer sets
  each value.

What none of this replaces: checks catch mechanical drift, and people
catch design drift. Keep the design review and the final review in the
workflow.
