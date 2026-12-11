# 0019 — Budget, model gateway and event delivery

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §16 and §21 describe budgets, a model gateway and outbound/inbound
events, but leave open where virtual keys travel, how spend is counted across
revisits, what raising a ceiling may do against `mandatory`, how deliveries
are retried, and how traces span a reconciler that holds no long-lived state.

## Decision
- **Gateway keys** are issued per lease (`IssueKey` with the JobSpec's
  `budget.maxUsd` as cap) and travel in lease credentials, outside the signed
  JobSpec and its digest. Only the key id is stored (`tasks.gateway_key_id`).
  The previous lease's key is revoked on re-lease, the task's key after
  `CompleteTask`. When the gateway's usage is authoritative it replaces the
  harness-reported cost.
- **Spend** is counted per node key over all visits: a node sent back by a gate
  or a rejection keeps what it spent, so a rework can be blocked. Costs roll up
  into the run and its parent runs at `CompleteTask`. Only agent tasks are
  budgeted. A node is checked before each task is created; an exhausted budget
  moves it to `blocked` with error `budget_exceeded` and emits
  `budget.exceeded`. The run keeps running.
- **RaiseBudget** (project owners) sets a new ceiling on the node (or the run)
  that replaces the policy value. Above the mandatory ceiling it is **refused**,
  not clamped, as admission does for `mandatory` (§10). A raise that leaves
  nothing to spend is refused; the same value again is a no-op. It is audited,
  emits `budget.raised` and unblocks the node.
- **Delivery** is a table, `webhook_deliveries`, one row per (event, sink),
  filled from the outbox in the transaction that marks the outbox row
  dispatched. Sinks make one attempt per call. Retries use exponential backoff
  with jitter (30s doubling to 1h, given up after 24h). `ErrPermanent`
  (4xx other than 408/429) fails at once. Operators can list and redeliver.
- **Webhooks** are signed `t=<unix>,v1=<HMAC-SHA256(secret, t.body)>`. Secrets
  come only from environment variables.
- **Inbound hooks** use the project name as webhook id. The SCM plugin
  verifies the request, and the server signals the running runs on the
  event's branch.
- **Traces** use derived ids: trace id = run UUID, span ids = hashes of
  run/node/task ids. Spans are emitted when their subject finishes. The
  JobSpec carries the task span's traceparent for the runner.

## Consequences
- A key is never written to the database, the JobSpec or evidence. A runner
  that crashes holds a key until its TTL (BACKLOG: revoke on lease expiry).
- Within a task, only the gateway's own cap (`max_budget`) stops spend. Between
  tasks, the engine does.
- Receivers dedupe by CloudEvents `id`. A webhook endpoint that is down for
  more than a day loses events unless an operator redelivers.
- Spans of a run can arrive out of order but always nest correctly. Nothing
  needs to remember open spans across replicas.
