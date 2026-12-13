# 0069 — Every lease's gateway spend is charged

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0066 (the settler settles keys, not tasks), ADR 0068

## Context

A task is charged what its gateway key spent (DESIGN §16.2), but only the
key of the lease that completes it: `CompleteTask` reads that key, and
the settler (ADR 0066) reads it again later. A task leased more than once
has had other keys (ADR 0068 records them all), and their spend was never
charged:

- a lease that expired (runner crashed or partitioned) while the agent
  had been calling the model; the task is requeued and leased again;
- a task cancelled with its run, or failed as `lost`, has no
  `CompleteTask` at all, so none of its spend is charged.

The node and run costs, which budgets are checked against, were too low.
And every lease got a key capped at the whole task budget (`maxUsd` in
the JobSpec), so a task leased three times (the default `MaxLeaseCount`)
could spend three budgets.

## Decision

1. **Settle keys.** `gateway_keys` gets `charged_usd` (what the task has
   been charged for this key), `ended_at` and `settles_at`; the task-level
   `tasks.usage_settles_at` is dropped. A key is charged once its lease
   ends:
   - at `CompleteTask` (authoritative gateway): the key's usage is read as
     before, added to the task, and recorded as `charged_usd`, with
     `settles_at` = completion + `UsageDelay` when the delay is above zero;
   - when the lease ends otherwise and the key is revoked (ADR 0068, or a
     new lease revoking the previous key): `settles_at` = revocation +
     `UsageDelay`, nothing charged yet.
2. **One settler.** The settler claims keys due (`FOR UPDATE SKIP LOCKED`,
   moving `settles_at` forward as the claim), reads `Usage`, and in one
   transaction adds `spend − charged_usd` to the task, rolls it up to the
   node, the run and their parents, sets `charged_usd`, clears
   `settles_at`, wakes the run (budget checks) and, when the difference is
   not zero, writes audit `task.usage_settled` and event
   `dev.bloomery.task.usage_settled` with `taskId`, `runId`, `leaseId`,
   `provisionalUsd` (charged before) and `settledUsd`. The completing
   lease's figure also replaces `result.gatewayUsage`. A failed read is
   retried; 24 hours after the lease ended the key keeps what it was
   charged (`task.usage_unsettled`). Without `AuthoritativeUsage` nothing
   is charged from keys.
3. **Task cost is a sum.** `CompleteTask` adds its lease's cost to the
   task instead of replacing it, so spend already charged for earlier
   leases stays.
4. **A new lease gets what is left.** When a task with earlier keys is
   leased again and its JobSpec caps the budget, the server reads those
   keys' usage now (taking the larger of that and `charged_usd`) and caps
   the new key at `maxUsd` minus that spend. A failed read fails the lease
   (it expires and is retried) rather than issue an uncapped key. If
   nothing is left the task fails with `budget_exceeded` ("earlier leases
   spent the task's budget") instead of getting a key.
5. **Migration.** Pending task settlements move to their keys. Keys whose
   lease already ended without completion are due at once, so spend the
   previous version missed in the last day is charged to those tasks,
   including tasks of finished runs.

## Consequences

- Node and run costs include every lease's spend; a requeued task can no
  longer spend more than its budget, beyond spend the gateway records
  after the next lease starts (up to `UsageDelay`).
- Finished runs' costs can still rise for up to `UsageDelay` (as with ADR
  0066) and, once, after the migration.
- A task that ran out of budget across leases fails rather than blocking
  for a raise; the node's next visit is subject to the usual budget check.
- Known risk, accepted (2026-12-13): a key's cap is checked against
  LiteLLM's own ledger, which it writes in batches (`proxy_batch_write_at`,
  10 s by default, plus jitter). A burst of calls inside one flush
  interval can spend past the cap. The settler still charges that spend
  to the task, node and run, so the accounting is right; the overspend
  itself is not prevented. Lowering `proxy_batch_write_at` narrows the
  window. Preventing it needs a gateway in the request path with its own
  ledger: before forwarding a call it reserves the call's worst-case cost
  (prompt tokens plus `max_tokens` at the model's price) against the key,
  refuses the call if the reservation does not fit, and settles to the
  real cost afterwards. Tracked in BACKLOG ("Verify loop ignores the budget; gateway cap can be overshot").
