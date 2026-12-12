# 0046 — Changed files from the trusted side

- Status: Accepted
- Date: 2026-12-12

## Context

A workflow often wants to act on what a step changed: send a change
under `core/ledger/**` to an SA review, skip a migration check when no
migration moved, ask a security reviewer when `auth/` was touched. Today
a gate can only read node `outputs`, which the agent writes: it can say
whatever it likes about what it changed. The runner already lists the
workspace's changes with git, outside the sandbox (ADR 0013, protected
paths), but only to match protected globs; neither the task result nor
the attestation carries the list.

Other systems route on changed paths: GitHub Actions `on.push.paths`
and dorny/paths-filter match `**` globs against the files a push
changed and expose booleans to later steps; CODEOWNERS routes reviews by
path at merge-request time. Bloomery needs the same inside a run, from
a source the agent cannot write.

## Decision

- After pushing, the runner computes the task's change with git outside
  the sandbox: from the parent of the first commit carrying the task's
  trailers to the pushed head (`git diff --numstat --no-renames`). That
  covers an agent or script commit, the merge commits of an integrate
  task, and a re-leased task that finds its commit already pushed. No
  commit means no change.
- The result carries `changes {files, fileCount, added, deleted,
  truncated}`: the paths sorted, at most 2000 of them (`truncated` when
  there are more; `fileCount` is the total), and the lines added and
  deleted (binary files count no lines). The task attestation carries the
  same object; the server rejects a completion whose result and
  attestation disagree, and stores it with the result.
- CEL sees `nodes['x'].changes` for the node's latest succeeded task (an
  empty change for nodes without one), so a foreach's changes are its
  integrated merge. `touches(changes, 'core/ledger/**')` is true when a
  listed path matches the glob (the protected-path syntax) or the list
  was truncated: it fails closed, so an agent cannot hide a path behind
  thousands of others.
- `run get -o json` and the API show a node's changes.

## Consequences

- A gate can route by what a node really changed, with the same globs as
  protected paths, and the evidence bundle records which files each task
  changed.
- Truncation makes `touches` true for very large changes, which is the
  safe reading for routing to review.
- CODEOWNERS at merge-request time stays the SCM's job; this is for
  routing inside the run.
