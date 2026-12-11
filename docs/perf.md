# Performance (M9)

How Bloomery behaves with 200 concurrent tasks on one PostgreSQL
(IMPLEMENTATION_PLAN M9). Reproduce with `make perf` (`PERF_RUNS=N` to change
the load); the test is `TestPerfConcurrentTasks` in
`cmd/bloomery/perf_integration_test.go`.

## Setup

- One server process and one embedded PostgreSQL 17 (default settings), on
  the same machine as everything else.
- 200 runs of a two-node workflow, all started at once (32 concurrent
  callers): one `agent` task (mock harness, process sandbox, local git
  workspace, signed attestation, artifact upload) and one `action` task
  (server-side SCM call).
- 4 runners × 50 slots, so every agent task can run at once.
- Machine: Apple M-series laptop, 8 CPUs, macOS, Go 1.26.

## Results

All 200 runs succeeded. 200 `StartRun` calls returned within 3 s; all runs
finished after 27 s (7.4 runs/s).

| measure | n | p50 | p95 | p99 | max |
|---|---|---|---|---|---|
| run: created → succeeded | 200 | 24.4 s | 25.8 s | 25.9 s | 26.5 s |
| agent task: created → started (queue) | 200 | 42 ms | 185 ms | 209 ms | 224 ms |
| agent task: started → finished | 200 | 3.2 s | 6.7 s | 8.3 s | 10.6 s |
| action task: created → started (queue) | 200 | 246 ms | 1.7 s | 1.9 s | 1.9 s |
| action task: started → finished | 200 | 629 ms | 1.1 s | 1.4 s | 1.4 s |

## Findings

- **Leasing scales.** With 200 slots free, an agent task waits for a lease
  for 42 ms (p50), even with 200 tasks created in the same second. The
  `FOR UPDATE SKIP LOCKED` lease query is not a bottleneck at this size.
- **Server-side actions were serial (fixed).** The first measurement had a
  single action worker per server: action tasks queued for 9 s (p50) and
  16.5 s (p95), and all runs took 37 s. The server now runs
  `ActionWorkers` (default 16) workers; leases keep them and other replicas
  apart. Queue time fell to 246 ms (p50) and 1.7 s (p95).
- **The rest is the machine.** An agent task does 0.6 s of work alone, but
  3.2 s (p50) when 200 run at once on 8 CPUs: git clones, sandbox
  processes, hashing and signing compete for the same cores as
  PostgreSQL and the server. Real deployments run runners on other hosts.
- **Run latency follows the engine's wakeup path**: created → succeeded is
  dominated by the agent task's duration under load plus the action task;
  reconcile and apply did not show up as a separate cost.

## Not measured

- PostgreSQL on another host, or with tuned settings.
- More than one server replica.
- Real agents (model latency dominates and is outside Bloomery).
