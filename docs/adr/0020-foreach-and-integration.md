# 0020 — Foreach children and branch integration

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §8.2 and §18.1 describe `foreach` and the `integrate` task, but the
child branch name `bloomery/run-<id>/<node>-<index>` cannot exist next to
the run branch `bloomery/run-<id>`: git refs are paths, and `x` and `x/y`
cannot both be branches. The design also leaves open how children are
stored, how they are named in evidence and expressions, and what an integrate
task does on a retry.

## Decision
- Child branches are siblings of the run branch:
  `bloomery/run-<id>-<node>-<visit>-<index>`. The visit keeps a revisited
  foreach from pushing onto an earlier visit's branches (pushes are never
  forced).
- A child is a NodeInstance with the foreach's key and visit plus
  `item_index` and `parent_node_id` (columns that existed since M2). Children
  beyond `maxParallel` are created `pending` and promoted as others finish,
  so the whole fan-out is visible from the start. `items` is evaluated once
  and kept in the foreach's outputs; a child reads its item from there.
- A failed child fails the run (v0.1 has no error branches). Children are
  not in `nodes[...]`; the foreach's `outputs.results` lists their outputs.
- Evidence names a child `<key>#<visit>[<index>]` (`NodePredicate.itemIndex`).
- The integrate task runs on a runner without a sandbox. Its merge commits
  carry the task trailers, so a retry that finds its commit at the branch tip
  reuses it, and a retry that finds only some merges done completes the rest.
  `onConflict: fail` aborts the merge, pushes nothing, and fails with
  `merge_conflict` listing the files.
- Base drift is checked where the work happens: the integrate task compares
  the fetched default branch on the runner, the open-MR action asks the SCM
  on the server. Both report `outputs.baseMoved`, and the server turns that
  into `branch.moved` when it records the result, so detection stays out of
  the pure reconciler. `onBaseMoved` supports `ignore` and `fail`; `rebase`
  is deferred.
- Harnesses see a child's work as `<key>[<index>]` in `RunRequest.NodeKey`
  (the mock harness scripts per item that way). No interface changed.

## Consequences
- A foreach of N items adds N child branches to the repository. Nothing
  deletes them yet (BACKLOG).
- `budget.nodeUsdMax` applies to the foreach as a whole, because children
  share its key.
