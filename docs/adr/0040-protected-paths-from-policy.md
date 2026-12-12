# 0040 — Protected paths from policy, with review instead of failure

- Status: Accepted
- Date: 2026-12-12

## Context

Verification runs in the agent's own sandbox, and the rules it checks
usually live in the repository the agent edits: lint configuration,
architecture tests, test fixtures. An agent that cannot make the checks
pass can loosen a rule or delete a test instead.

`Project.spec.verify.protectedPaths` (ADR 0013) already catches this: the
runner lists the workspace's changes with git outside the sandbox after
every agent round, and a hit fails the task with
`protected_path_modified`. Two things are missing:

- Only the project owner sets the list. An organization or unit cannot
  require that `.golangci.yml` or `arch_test.go` stay untouched in every
  project.
- The only outcome is failure. Some changes to protected files are
  legitimate (a new architecture rule that comes with the feature, a test
  the story is meant to change). Today they need a person to make the
  change outside Bloomery.

## Decision

### Policy fields

| Field | Op | Meaning |
|---|---|---|
| `verify.protectedPaths` | superset | Globs (`**` for any depth) added to the project's `verify.protectedPaths`; lower layers can only add. |
| `verify.onProtectedChange` | ordered: `review` < `fail` | What a hit does. Unset means `fail`, as before. |
| `verify.protectedReviewRoles` | superset | Job roles that must each approve a hit under `review`. |

The JobSpec's `verify.protectedPaths` is the union of the project's list
and the policy's. `verify` also carries `onProtectedChange` and
`reviewRoles`. When `review` is in effect but no role is listed, the
JobSpec says `fail`: nobody could approve, so the task fails closed.

`ordered` makes `fail` the stricter value. An organization that puts
`onProtectedChange: fail` in `mandatory` stops every project from
switching to review, and a role listed above cannot be removed below.

### Runner

Under `fail` nothing changes: a hit after any agent round fails the task
at once.

Under `review` the rounds are not interrupted. After the agent loop
succeeds, the runner lists the changes once more (git outside the
sandbox, as before), keeps those that match a protected glob, commits and
pushes as usual, and reports them in `TaskResult.protected_changes`. It
also uploads artifact `protected-changes` (`.bloomery/protected-changes.diff`,
`git diff <base>..<commit>` limited to those files, at most 1 MiB) so a
reviewer can read exactly what changed. The attestation's
`protectedChanges` lists the files.

What counts is the final commit: an edit reverted in a later round
changes nothing that lands, so it needs no review. Under `fail` the check
stays per round, as ADR 0013 decided.

### Server

`CompleteTask` accepts `protected_changes` only on a succeeded task whose
leased JobSpec says `review`, and only paths that match one of its
protected globs, at most 500 of them. Anything else is rejected as
invalid. The task row stores `{files, roles}`, the roles taken from the
leased JobSpec, never from the runner.

### Engine

A task node whose succeeded task carries protected changes moves to
`waiting_approval` instead of `succeeded`. It stays there until every
required role has an approval: then it succeeds, with
`outputs.protectedReview: {files, approvedBy}` added to the task's
outputs, and the run moves on. A rejection fails the node with
`protected_change_rejected` and the reviewer's comment, which fails the
run. The pure reconciler reads the roles from the task, so it needs no
I/O.

### Deciding

The existing approve and reject calls decide it, from the CLI, the Inbox
or chat. A foreach child is named `key[index]`, since the children of
one foreach share a key.

- The approver must hold a required role that no earlier approval has
  covered yet. The approval records that role (`approvals.role`), so one
  person counts for one role, and the engine checks coverage role by
  role.
- Separation of duties always applies: neither the person who started
  the run nor the one the node ran for may approve the agent's change to
  the checks.
- Inbox items of kind `protected_change` list the files and the roles
  still missing; the diff is the task's `protected-changes` artifact.

## Consequences

- Policy can make lint configs, architecture tests and CI files
  untouchable everywhere, or reviewable by a named role, and the decision
  is in the audit log and the run's evidence.
- Script and integrate tasks are not checked: their commands come from the
  workflow, not from an agent.
- The review happens after the commit is pushed to the run's branch, but
  nothing after the node runs until it is approved, and a merge request is
  opened only by a later node.

## Alternatives considered

- **Only a policy list, still failing:** simplest, but leaves the real
  case, a legitimate change to a protected file, outside Bloomery.
- **A `review` without roles that falls back to project owners:** another
  authorization path to explain; failing closed is clearer.
- **Reviewers as any one of several roles:** with a superset merge,
  adding a role would then loosen the rule. Requiring one approval per
  listed role makes adding a role stricter, as superset should.
- **A separate human node inserted by the engine:** would change the
  run's graph at runtime and the node keys people see; waiting on the
  task's own node keeps the workflow as written.
