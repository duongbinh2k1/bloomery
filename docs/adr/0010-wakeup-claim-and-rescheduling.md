# 0010 — Wakeup claim, locking and rescheduling

- Status: Accepted; poison runs amended by ADR 0067 (held, not failed)
- Date: 2026-12-10

## Context
DESIGN §9.2 sketched workers that claim 32 wakeups, take a try-lock per run
and "delete the wakeup" after Apply. Implementing it raised gaps: deleting
loses future timers; a batch claim held across per-run work blocks other
workers; events arriving mid-reconcile; whose clock is `now`; and runs whose
state cannot be reconciled.

## Decision
- **One transaction per run.** A worker claims one due wakeup with
  `FOR UPDATE SKIP LOCKED LIMIT 1`, then `pg_try_advisory_xact_lock` on the
  run. If the lock is taken it postpones that wakeup by 50 ms and commits, so
  workers move on to other due runs; the writer holding the lock wakes the run
  again (`LEAST(due_at)`), so nothing waits longer.
- **Every writer takes the run lock first** (blocking `pg_advisory_xact_lock`):
  API calls, the lease sweeper and, from M3, `CompleteTask`. Then it changes
  state and upserts the wakeup (`LEAST(due_at)`) with `NOTIFY`. So nothing
  changes a run while it is reconciled, and no sequence column is needed.
- **Rescheduling, in the Apply transaction:** run finished → delete; the
  decision changed something → `due_at = now` (reconcile again); otherwise
  `WakeAt` set → `due_at = WakeAt` (a timer); otherwise delete.
- **One clock:** `now` is the database transaction time.
- **Poison runs:** if `Reconcile` returns an error or panics, the run fails
  with `engine_error` and its nodes and tasks are cancelled. Database errors
  roll back and are retried.
- **Idempotency keys** use the node instance id (unique per activation) and
  the attempt, so no deterministic UUIDs are needed.
- `LISTEN` holds one pooled connection: the database URL must not point at a
  transaction-mode pooler.

## Consequences
- Crash anywhere before commit leaves the wakeup, so the run is retried;
  tests crash at every apply, before and after commit.
- The audit chain lock is taken after the run lock everywhere, so lock order is
  run → (task row) → audit → wakeup and cannot cycle with workers, which only try-lock.

## Alternatives considered
- Batch claim with `claimed_until`: more columns, needed only at higher scale.
- A `seq` column bumped by writers: unnecessary once all writers take the run lock.
