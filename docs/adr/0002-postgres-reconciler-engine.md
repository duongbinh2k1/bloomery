# 0002 — Reconciler engine on Postgres, no Temporal in v0.1

- Status: Accepted
- Date: 2026-12-10

## Context
The engine must never lose or duplicate a step across crashes and must run
on several replicas (DESIGN G5), while production may depend only on
PostgreSQL (G2). Durable-function engines (Temporal) satisfy G5 but add a
cluster to operate and replay-determinism rules for workflow code.

## Decision
The engine is a reconciler (DESIGN §9): a pure function
`Reconcile(snapshot, state, now) → Decision`, applied by an `Applier` in one
Postgres transaction together with outbox events, audit and wakeups.
Triggering uses a `run_wakeups` table read with `FOR UPDATE SKIP LOCKED`,
a per-run advisory lock, `LISTEN/NOTIFY` plus a 1 s poll. An
`ExecutionBackend` interface leaves room for a Temporal backend later; it is
not implemented in v0.1.

## Consequences
- Only Postgres to operate; no leader election.
- `Reconcile` is table- and property-testable without a database.
- Throughput is bounded by one Postgres cluster (fine for v0.1 scale, A6).
- We own the correctness of wakeups, leases and idempotency: crash and
  concurrency tests are mandatory and may not be skipped.

## Alternatives considered
- Temporal: proven durability, but a second stateful system and determinism constraints.
- A queue (Kafka/NATS) plus workers: extra infrastructure and still needs a state store.

## Implementation notes (M2)
- `Reconcile` lives in `internal/engine/reconcile*.go`. It is checked with table tests and two
  rapid properties: a random-environment simulation that must always finish, and invariants
  on arbitrary multi-node states.
- The claim, locking, rescheduling and poison-run rules that §9.2 left open are in ADR 0010.
- `Apply` writes state, tasks (idempotency key = node instance id + attempt), artifacts,
  outbox events and one audit entry per decision in the worker's transaction.
- Crash safety is tested by panicking at every apply of a run, before and after commit, and
  comparing with a clean run. Concurrency is tested with 4 engines × 200 runs. Both run with
  `-count=50` nightly (`make test-stress`).
- The `ExecutionBackend` interface is still not implemented; nothing in M2 needed it.
