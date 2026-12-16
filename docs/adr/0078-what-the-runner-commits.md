# 0078 — What the runner commits, on any repository

- Status: Accepted
- Date: 2026-12-15

## Context

The starter pack (ADR 0075) had run with a real agent only on small
projects written for it. On 2026-12-15 it ran on two open-source projects
(`examples/real-run/oss`): `fix-issue` on python-tabulate with one of its
open issues, and `upgrade-deps` on wade, a JavaScript library still on
gulp 3. Two failures came from what the runner commits:

1. **Staging failed on a repository that ignores dotfiles.** The runner
   staged the work tree with `git add --all -- . ':(exclude).bloomery/…'`
   to keep its own files (outputs, knowledge, lessons, the harness state
   directory) out of the commit. python-tabulate's `.gitignore` has `.*`,
   and git fails an `add` whose pathspec names an ignored path, so the
   task failed before its checks ran. A `.gitignore` that re-includes
   `.bloomery/` would, the other way, have brought those files back.
2. **The agent committed `node_modules`.** wade has no `.gitignore`. The
   agent ran `npm install` to test the upgrade and left the directory
   behind; nothing told it that everything left in the work tree is
   committed. The secret scan stopped the push (test fixtures inside
   dependencies), so nothing leaked, but the run failed for a reason the
   agent could not have known about.

A third failure, a lockfile line taken for a password, is recorded in
ADR 0032's update of the same date.

## Decision

- **Staging** is two commands: `git add --all -- .`, then
  `git reset --quiet -- <the runner's paths>`. The reset unstages the
  runner's files whatever `.gitignore` says, and does nothing when they
  were ignored. The tree the checks ran on (ADR 0077) is staged the same
  way, so the two cannot disagree.
- **The system prompt** tells the agent that every file it leaves in the
  working directory is committed unless the repository's `.gitignore`
  excludes it, so it should not leave installed dependencies, build output
  or caches behind: delete them, or add them to `.gitignore` when the
  repository does not ignore them yet.

## Consequences

- Any repository can be used whatever its `.gitignore`; a test stages
  with one that ignores every dotfile, one that re-includes `.bloomery/`,
  and one that ignores everything but the change.
- An agent cleans up after itself or ignores what it creates. On the
  rerun, the agent left no `node_modules` behind. A repository without a
  `.gitignore` may gain one in the agent's change, which the reviewer
  sees.
- Still up to the agent: a model that ignores the instruction commits its
  leftovers, and the secret scan or the reviewer catches them.
