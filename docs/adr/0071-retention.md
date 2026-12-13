# 0071 — Retention for outbox rows, deliveries and idempotency keys

- Status: Accepted
- Date: 2026-12-13
- Amends: DESIGN §21 (outbox and deliveries), §24 (idempotency keys), §27.1 (server config)

## Context

Three tables only ever grew:

- `outbox`: every state change writes a row (DESIGN §21). The dispatcher
  claims undispatched rows, inserts one `webhook_deliveries` row per
  matching sink and sets `dispatched_at` in one transaction. Nothing else
  reads a dispatched row: there is no event replay, `WatchRun` and the UI
  read run state, metrics read runs and tasks. The only later reader is
  `ListDeliveries`/`Redeliver`, through a delivery's `outbox_id`.
- `webhook_deliveries`: one row per (event, sink), `pending` while it
  retries (by default for 24h after the event), then `succeeded` or
  `failed` with `finished_at` set. `bloomery events redeliver` puts any
  delivery back to `pending` and clears `finished_at`.
- `idempotency_keys`: `StartRun` and `SendSignal` store
  `(actor, method, key)` with the request hash and the result, so a retry
  returns the same run or signal (DESIGN §24). Issue and tracker triggers
  use `<provider>:<delivery id>:<workflow>` as the key, behind the
  `inbound_deliveries` dedupe, which keeps delivery ids for 30 days and
  forgets an id whose handling failed so the provider's retry gets
  through. The CLI and the UI send a fresh key per action and retry within
  seconds; providers retry webhooks within hours (GitHub's manual
  redelivery reaches three days back).

Other dedupe and bookkeeping tables were reviewed and left out:
`inbound_deliveries` already prunes itself (30 days); `schedule_fires`
holds each schedule's latest slot, from which the next one is computed;
`tasks.idempotency_key` and `tasks.complete_key` belong to their task and
live as long as the run; `audit_log` and `audit_checkpoints` are evidence
(DESIGN §20) and append-only by trigger.

## Decision

1. **What is deleted.**
   - A delivery once it is finished (`status <> 'pending'`) and its
     `finished_at` is older than the event retention. Pending deliveries,
     including redelivered ones, are never deleted, however old.
   - An outbox row once it is dispatched, its `dispatched_at` is older
     than the event retention and none of its deliveries remain. An
     undispatched row is never deleted. A dispatched row never gets new
     deliveries, so the check cannot race with the dispatcher, and the
     foreign key from `webhook_deliveries` backs it up.
   - An idempotency key once its `created_at` is older than the key
     retention. A retry after that is a new request.
2. **Defaults.** Events (outbox rows and finished deliveries) 30 days, the
   same as `inbound_deliveries`, long enough to inspect and redeliver a
   failure. Idempotency keys 7 days: far past any client retry, and past
   the window in which a provider may redeliver a webhook whose handling
   failed (a successfully handled delivery id stays deduplicated by
   `inbound_deliveries` for 30 days regardless).
3. **Config.** `retention: {events, idempotencyKeys}` in `server.yaml`.
   As elsewhere in the server config, zero takes the default; a negative
   duration keeps the rows forever; a positive one must be at least 24h,
   the longest retry window built in (`events.retryFor`), so a typo such as
   `30m` cannot turn retries into duplicate runs. There is no key for the
   audit log.
4. **The job.** Package `internal/retention`: every server process prunes
   at start and then hourly. A pass reads the database clock once
   (`DBNow`, as the engine does) and, for each table, deletes the oldest
   rows past the cutoff in batches of 1000, each batch a single
   `DELETE … WHERE id IN (SELECT … ORDER BY … LIMIT n FOR UPDATE SKIP
   LOCKED)` statement, until a batch comes back short. Deliveries go
   first, so an event whose deliveries were just deleted goes in the same
   pass. `SKIP LOCKED` lets replicas prune at once without waiting on each
   other or on writers, and each counts only the rows it deleted. Counts
   are logged at info when non-zero; errors are logged and the next pass
   retries.
5. **Indexes.** Migration 0036 adds partial indexes on
   `outbox (dispatched_at) WHERE dispatched_at IS NOT NULL` and
   `webhook_deliveries (finished_at) WHERE status <> 'pending'`, and
   `idempotency_keys (created_at)`; the outbox check uses the existing
   `(outbox_id, sink)` unique index. Pending work is not in the new
   partial indexes, so they cost the dispatcher's hot path little.
6. **No audit or events.** Pruning changes no resource, run or decision:
   the rows are bookkeeping whose meaning is already recorded elsewhere
   (each event's state change is in `audit_log`; a delivery's outcome was
   logged and a redelivery audited). Like the gateway key rows of ADR
   0068, they get no audit entry; an outbox event about pruning the outbox
   would feed itself. Principle 5 of DESIGN §3 (state changes carry audit
   and outbox in one transaction) is about domain state, not this
   housekeeping.

## Consequences

- The three tables stay bounded by traffic over the retention instead of
  by the age of the installation; vacuum reclaims the space.
- `bloomery events deliveries` no longer lists deliveries finished more
  than 30 days ago, and those can no longer be redelivered. Raise
  `retention.events` (or set it negative) to keep them longer.
- A client that retries with the same `Idempotency-Key` more than seven
  days later starts a second run or sends a second signal.
- Migration 0036 builds the indexes in its transaction, which blocks
  writes to those tables while it runs; on a large existing `outbox` that
  takes a short maintenance window. The first pass after upgrading may
  delete many rows; it does so in batches.
