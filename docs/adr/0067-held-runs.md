# 0067 — The engine holds runs it cannot process

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0010 (poison runs)

## Context

ADR 0010 fails a run with `engine_error` when `Reconcile` returns an error
or panics. `Reconcile` returns errors only when the state contradicts the
snapshot (a node missing from it, a running node without a task); workflow
failures such as a failing expression or a policy refusal already become
node failures. So `engine_error` almost always means a bug in Bloomery,
and failing the run throws away its approvals and agent work even when the
next release fixes the bug.

Worse, errors while loading a run (`Load`: decoding its snapshot, inputs,
task results, outputs) never reached that path. The transaction rolled
back, the wakeup stayed due, and since workers claim the oldest due wakeup
first, they claimed that run again every second, forever. A probe with
one undecodable run and one healthy run (2026-12-13): with one worker the
healthy run never started; with the default four it did, but four such
runs on a replica would stop its engine. Nothing showed it except logs.
Decoding fails only on a type mismatch (every column is `jsonb`), so after
an upgrade that changes a field's type, or a hand edit.

## Decision

1. **Classify.** `Load` wraps decoding errors in `engine.ErrCorruptState`.
   Database errors still roll back and are retried.
2. **Hold, do not fail.** When `Load` returns `ErrCorruptState`, or
   `Reconcile` returns an error or panics, the engine sets
   `runs.held_reason` and `runs.held_at` and deletes the run's wakeup, in
   the transaction that claimed it, with audit `run.held` and event
   `dev.bloomery.run.held` (`runId`, `reason`). The run keeps its status
   (`pending` or `running`), the way a cancel request is a column, not a
   state. With no wakeup the run cannot loop, as ADR 0010 required.
3. **Held runs are skipped.** Writers still record what happens: a task
   completes, a signal or decision arrives, each waking the run as
   before. The engine deletes the wakeup of a held run without
   reconciling it. Task leases are not cancelled; their results wait for
   the resume.
4. **Resume.** `bloomery run resume <id>` (`RunService.ResumeRun`,
   org-admin, idempotent) clears the hold, wakes the run, and audits
   `run.resume` with event `dev.bloomery.run.resumed`. The engine then
   reconciles at the current time, so timers and deadlines that came due
   meanwhile fire, as after an outage. If it still cannot, the run is held
   again with the new reason.
5. **Cancel.** `run cancel` on a held run records the request and clears
   the hold, so the reconciler cancels it: the cancel path runs before any
   node is stepped, so a bug in a node does not stop it. A run whose state
   cannot be loaded is held again; it stays held, harmlessly, until its
   data is repaired.
6. **Other readers back off too.** The chat notifier (ADR 0037) claimed
   its oldest message the same way; a message about a run that cannot be
   loaded now takes the notifier's retry backoff instead of being claimed
   ahead of the others. API actions on such a run (approve, signal…) are
   refused with a conflict; reading it returns the run without nodes.

## Consequences

- An engine bug costs a pause, not the run: upgrade, then resume.
- A run that cannot be loaded no longer occupies a worker or hides.
- Held runs count as active, so a schedule that skips while its previous
  run is going keeps skipping until the held run is resumed or cancelled.
- The API, CLI and UI show `heldReason`; there is no separate metric
  (the server exports no Prometheus metrics); the event is for alerting.
