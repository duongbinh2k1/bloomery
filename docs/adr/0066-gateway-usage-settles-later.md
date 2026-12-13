# 0066 — Gateway usage settles after the task

- Status: Accepted; settling moved from tasks to keys by ADR 0069
- Date: 2026-12-13
- Amends: ADR 0019 (budget, model gateway)

## Context

ADR 0019 reads a task's spend from the gateway once, when the runner
completes the task, rolls it up into the node and the run in that
transaction, and revokes the key. With an authoritative gateway, that
figure replaces the cost the harness reported.

LiteLLM writes spend to its database in batches: every
`proxy_batch_write_at` seconds (10 by default) plus up to 5 seconds of
jitter, backing off up to 30 seconds when a write fails; its own watchdog
allows 2 × (30 + 10 + 5) = 90 seconds (`litellm/constants.py`,
`litellm/proxy/proxy_server.py` in `main-stable`, checked 2026-12-13). A
key's spend lags its requests. A real run of
`examples/real-run` through LiteLLM on DeepSeek (2026-12-13) showed it:

| task | LiteLLM's spend logs | recorded at completion |
|---|---|---|
| analyze | $0.0104 | $0 |
| design | $0.0141 | $0.0074 |
| build | $0.0287 | $0.0287 |
| build (rework) | $0.0273 | $0.0261 |

The run was recorded at $0.062 for $0.081 spent, 23% under. A task whose
last call ends just before it completes loses most of that call. Budgets
are checked against the recorded figures, so they let through what they
should stop.

Reading later is not enough on its own: once a key is deleted, LiteLLM's
`/key/info` answers from its deleted-keys table with the spend as of the
deletion. Its spend logs (`GET /spend/logs?api_key=<key hash>`) keep every
request, deleted key or not.

## Decision

1. **A gateway says how late its usage can be.** `gateway.Info` gets
   `UsageDelay`: how long after a request the key's `Usage` may still
   change. Zero means `Usage` is final at once (passthrough, which reports
   nothing). LiteLLM: 2 minutes by default (`usageDelay` in its config), above
   its own 90-second watchdog.
2. **Usage outlives the key.** `Usage` reports a revoked key's spend too;
   `ErrUnknownKey` is only for a key the gateway never issued. LiteLLM
   checks the key exists (`/key/info`, which knows deleted keys) and sums
   its spend logs.
3. **Completion records a provisional figure.** `CompleteTask` reads usage
   and rolls it up as before, revokes the key as before, and when the
   gateway's `UsageDelay` is above zero sets `tasks.usage_settles_at` to
   the completion time plus the delay.
4. **A settler reads it again.** Every server replica runs a settler (every
   15 seconds) that claims tasks due to settle (`FOR UPDATE SKIP LOCKED`),
   reads `Usage`, and in one transaction sets the task's cost, rolls the
   difference up into its node, its run and their parents, clears
   `usage_settles_at`, and writes audit `task.usage_settled` and event
   `dev.bloomery.task.usage_settled` (`taskId`, `runId`, `provisionalUsd`,
   `settledUsd`) when the figure changed. A failed read is tried again a
   delay later; 24 hours after completion the task is left at its
   provisional cost with audit `task.usage_unsettled`.

## Consequences

- Recorded costs match what the gateway billed, a minute or so after each
  task, finished runs included.
- Between completion and settling, a budget check (before a node's next
  task) sees the provisional figure. Within a task, the gateway's own cap
  (`max_budget`) still stops the agent.
- Keys are still revoked at completion: a late read needs no live key.
- The gateway conformance suite checks that a revoked key's usage stays
  readable. An out-of-process gateway built before this ADR reports
  `UsageDelay` zero and behaves as before.
