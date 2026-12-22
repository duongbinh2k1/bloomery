# 0081 — Retention for the runner's cache

- Status: Accepted
- Date: 2026-12-23
- Amends: DESIGN §13.4 (template images), §23 (plugin interfaces), §27.2
  (runner config); ADR 0017

## Context

A runner keeps two things so tasks start faster, and never deleted either:

- a bare mirror per repository URL under `cacheDir/repos`, whose objects
  task checkouts borrow (`git clone --reference`) until the task ends;
- an image per distinct template, `localhost/bloomery-template:<key>`, in
  the container runtime (ADR 0017). Changing one setup step leaves the old
  image behind.

Both can be made again on the next use, so only disk space is at stake.
Deleting one in use is not harmless: a checkout whose mirror is gone loses
objects. Several runner processes may share a `cacheDir`, and several
runners a container runtime.

## Decision

1. **One rule for both.** An entry unused for `cacheRetention` (runner.yaml;
   default 30 days) is removed, at start and then hourly. Negative keeps
   everything; a positive value must be at least 24h, as for the server's
   retention (ADR 0071).
2. **Use is a file lock.** Each entry has a `.use` file next to it. A task
   holds it shared while it needs the entry and touches it at both ends, so
   its mtime is the last use. The pruner takes it exclusively without
   waiting and skips an entry it cannot lock. A crash releases the lock.
   The lock files stay after the entry is removed: deleting one that
   another process has open would let two of them hold it.
3. **Templates are recorded in the cache too,** one file per template under
   `cacheDir/templates` with the reference the provider returned. The
   provider deletes the image: `TemplateBuilder` gains `RemoveTemplate(ctx,
   ref)`. It ignores images it did not build and fails, rather than
   breaking it, while a sandbox needs the image; the pruner tries again an
   hour later.
4. **What earlier runners left.** Their mirrors have no `.use` file and age
   from the first time the new runner sees them. Their template images are
   not recorded and stay until the template is used again; `docker image ls
   localhost/bloomery-template` lists them for removal by hand.

## Consequences

- The first task after a long pause clones or builds again.
- Two runners with separate `cacheDir`s on one container runtime do not see
  each other's use. One may remove an image the other used yesterday, which
  then builds it again. If that lands between the other's build and the
  start of its sandbox, that task fails with `sandbox_failed`.
- A runner from before this decision does not mark its use. Upgrade all
  runners that share a `cacheDir` together.
- `TemplateBuilder` is a breaking change for Go providers outside this
  repository. It is not part of the gRPC protocol.

## Alternatives considered

- Age by the image's creation time: needs no record, but rebuilds templates
  in daily use every month.
- `docker image prune` by label: removes every image without a container,
  including those used an hour ago.
- Cloning without `--reference`, so mirrors are never borrowed: copies the
  whole history for every task.
