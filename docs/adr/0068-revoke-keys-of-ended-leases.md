# 0068 — Gateway keys are revoked when their lease ends

- Status: Accepted; charging those keys decided in ADR 0069
- Date: 2026-12-13
- Amends: DESIGN §16.1 (M6 key lifecycle)

## Context

A runner leasing an agent task gets a gateway key capped at the task's
budget, valid for the lease plus an hour (DESIGN §16.1). The server
revoked it in two places only: after `CompleteTask`, and when the task was
leased again (the previous lease's key). A lease can end without either:

- the lease expires (runner crashed, partitioned, or slow) and the sweeper
  requeues the task, or fails it as `lost` after `MaxLeaseCount`;
- the run is cancelled, a deadline passes or a sibling fails, and the
  engine cancels the task; the runner's `CompleteTask` is then refused.

In those cases the key stayed valid until its TTL. A runner that lost its
lease may still be running the agent, so the key kept spending the
budget, and a requeued task that was leased again had two live keys. The
revocation on re-lease was also best effort: a failed call was logged and
the old key forgotten, since `tasks.gateway_key_id` holds only the current
one.

## Decision

1. **Track every key.** A new table `gateway_keys` records each key the
   server issues: its id, task, lease and expiry, and when it was revoked.
   The row is written in the same transaction that sets
   `tasks.gateway_key_id`; if that fails the key is revoked at once.
2. **A key lives while its lease does.** A key is due for revocation once
   its task no longer holds that lease: the task's `lease_id` differs or
   its status is not `leased`/`running`. This is the same test
   `CompleteTask` and heartbeats apply (`holds`), and it never becomes
   false again, so there is no race with a lease coming back.
3. **One revoke path.** `CompleteTask` and a new lease still revoke at
   once; the gateway upkeep loop (`RunGatewayUpkeep`, which also settles
   usage, ADR 0066) revokes keys due for revocation every 15 s, oldest
   first, 64 per step. A successful revoke, or `gateway.ErrUnknownKey`,
   sets `revoked_at`; a failure is retried next step. Keys past their
   expiry are not tried: the gateway already refuses them. Revocation is
   idempotent (`gateway.Gateway.RevokeKey`), so replicas revoking the same
   key is harmless.
4. **Migration.** Existing keys are copied in: live leases' keys as live,
   others still within a day of their task's end as due, so the first
   upkeep step revokes them; older keys have expired.

Key rows are bookkeeping for a credential the server already holds, like
`usage_settles_at`: they get no audit entry or event.

## Consequences

- A runner that loses its lease stops being able to spend within one
  upkeep step after the sweeper or the engine ends the lease.
- Spend made under a key whose lease ended is still not charged to the
  task: only the current lease's key is read at `CompleteTask` and by the
  settler, and a cancelled or lost task has no `CompleteTask` at all.
  `gateway_keys` lists those keys, so charging them is possible without
  another schema change.
