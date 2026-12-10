# Bloomery — v0.1 Implementation Plan

> **Canonical version.** Vietnamese translation: [`../vi/IMPLEMENTATION_PLAN.md`](../vi/IMPLEMENTATION_PLAN.md). Any change must update both files in the same commit.

This document splits v0.1 into **sequential** milestones. Each milestone must meet all of its acceptance criteria (DoD) before moving to the next. Every "§" reference points to a section of `docs/en/DESIGN.md`.

Conventions for every milestone:
- `make lint test` is green.
- Every new behavior has tests.
- Update `docs/` if the implementation differs from the design (with an ADR if it is an architectural decision).
- No TODO without an issue or a note in `docs/BACKLOG.md`.

---

## M0 — Project skeleton

**Goal:** the repo builds, CI runs, and `bloomery dev` starts an empty server with embedded Postgres.

Work:
1. `go.mod` (module `github.com/<org>/bloomery`). Directory layout per §26 (create empty packages with `doc.go`).
2. Makefile:
   - `build`, `test`, `test-integration`, `lint` (golangci-lint), `generate` (buf + sqlc), `web` (build UI), `e2e`.
3. `buf.yaml`, `buf.gen.yaml` (go + connect-go + ts). An empty proto `bloomery/v1/health.proto` with `HealthService.Check`.
4. `internal/store`: pgx pool, embedded goose migrations, migration `0001_init.sql` (tables `resources`, `resource_revisions`, `audit_log`, `outbox`).
5. `internal/devenv`: start embedded Postgres in `./.bloomery/pg` on a random port.
6. `cmd/bloomery`: subcommands `dev`, `server`, `migrate`, `version`.
7. CI (GitHub Actions or GitLab CI): lint, unit, integration (embedded Postgres).
8. Write ADRs 0001–0003 and 0009.

DoD:
- `bloomery dev` prints a URL; `curl -X POST .../bloomery.v1.HealthService/Check -d '{}'` returns OK.
- `bloomery migrate status` works against an external Postgres (env var `BLOOMERY_DATABASE_URL`).

---

## M1 — Resource store, admission, policy

**Goal:** apply/get/list resources with schema validation; compute and explain effective policy.

Work:
1. `pkg/resource`: Go structs for `Organization`, `Unit`, `Project`, `Policy`, `Pack`, `Workflow`, `AgentProfile`, `SandboxTemplate`, `DataPlan`, `RunnerPool`, `Skill`, `McpServer`, `Webhook`, `PluginInstall` (§6). Generate JSON Schema.
2. `internal/resource`: store with generations and revisions. Admission pipeline: schema, semantics, authz (allow-all in dev for now), policy, hook.
3. `internal/expr`: CEL environment, `${{ }}` templates, cost limit, extension functions (§8.3).
4. Workflow graph validator (§8.4).
5. `internal/policy`: field registry with the 6 operators (§10.2), merge algorithm, clamp, explain (§10.3), v0.1 fields (§10.4). **Golden tests** for at least 15 scenarios: loosening rejected, clamped defaults, empty subset, ordered enum, multiple nested unit layers…
6. `ResourceService` proto and handler (Apply, Get, List, Delete, ListRevisions, ExplainPolicy, ExportSchema).
7. CLI: `apply`, `get`, `policy explain`, `schema export`.
8. Audit hash chain (§20) for apply and delete. `bloomery audit verify`.
9. ADRs 0004, 0005.

DoD:
- `bloomery apply -f examples/` creates a sample org, unit, project, policy and workflow.
- A project-level policy that raises `agent.maxTurns` above the unit level is rejected, and the error names the correct field and layer.
- `bloomery policy explain` prints the correct source of each field.
- A workflow with an unbounded cycle is rejected.

---

## M2 — Core engine (no runner needed)

**Goal:** runs progress through server-side nodes; durable across crashes.

Work:
1. Migrations: `runs`, `node_instances`, `tasks`, `approvals`, `signals`, `timers`, `run_wakeups`, `artifacts`, `attestations` (§7.3).
2. `internal/engine/reconcile.go`: pure `Reconcile` function for `gate`, `human`, `wait`, `agent`/`script` (only emits `EnqueueTasks`) and `action` (called through the interface with a stub) nodes. Handles `next`, `then/else`, `maxVisits`, `onReject.goto/maxRejects`, `feedback`, run completion.
3. `Applier` (transaction: state + outbox + audit + wakeup), worker (`SKIP LOCKED` + advisory lock + LISTEN/NOTIFY + poll), timers, lease sweeper.
4. Snapshot at run creation: workflow revision, effective policy down to the Workflow layer, `baseCommit` (left empty until M3).
5. `RunService`: StartRun, GetRun, ListRuns, CancelRun, SendSignal, WatchRun. `InboxService`: ListInbox, Approve, Reject (including `separationOfDuties`, generating `retro-<node>.md` as an artifact).
6. Authz (§11.2): scoped RBAC + job roles, static users in the dev profile.
7. Tests:
   - Table tests for the reconciler (≥ 30 cases).
   - Property tests (rapid).
   - Concurrency: 4 workers × 200 runs.
   - Crash: inject a panic after Apply but before commit, or after commit; verify nothing is lost or duplicated.
8. ADR 0002.

DoD:
- A workflow with only gate/human/wait nodes runs to completion via the CLI (`run start`, `inbox approve`, `run signal`).
- A rejection returns to the correct node with `feedback` in context. Exceeding `maxRejects` fails the run.
- Crash and concurrency tests pass 50 times in a row (`-count=50`) in nightly CI.

---

## M3 — Runner, process sandbox, mock harness, local SCM (first e2e)

**Goal:** agent/script nodes really run on a runner; first e2e demo.

Work:
1. `pkg/plugin/{sandbox,harness,scm,signer,artifact}` interfaces (§13, §15, §18.2, §19.3). Builtin registry.
2. Plugins: `sandbox-process`, `harness-mock`, `scm-local`, `signer-file`, `artifact-fs`.
3. `RunnerService` (§12.2): Register (join token), LeaseTask (long-poll, capability matching), Heartbeat, StreamLogs, UploadArtifact, CompleteTask (lease and digest checks, idempotent).
4. JobSpec (§12.3) with `jobspec_digest` per JCS (RFC 8785).
5. `runner/`: client, lease loop, pipeline §12.4 (without verify, unsigned), git workspace (clone with reference cache), commits with trailer, push.
6. Run-branch strategy for sequential nodes (§18.1). Record `baseCommit` in the snapshot.
7. Action `scm.openMergeRequest` (local).
8. `examples/demo-repo` (e.g. a small Go or Python library with tests) and `examples/workflows/demo.yaml`.
9. `bloomery demo` (first version): agent → gate → human (auto-approved via API in the demo) → script → open MR.

DoD:
- `bloomery demo` finishes in < 60s on a laptop, the run is `succeeded`, the run branch has the agent's commit, and a local MR record exists.
- Killing the runner mid-task: the task is re-leased and completes. No duplicate commits (checked via idempotency).

---

## M4 — Verification loop, Claude Code harness, Docker sandbox, egress

**Goal:** self-verification; run real agents in containers with network control.

Work:
1. Verify loop (§17.1): checks `build`, `test`, `contract`, `protectedPaths`. `verify-report.json`. Resume the harness with an error summary.
2. Artifact contracts from packs (`artifactTypes`, `requiredHeadings`, JSON Schema).
3. `harness-claudecode` (§15.2): Prepare (skills, MCP, AGENTS.md), Run, Resume, parse JSON output. Tested with a **fake CLI** (a script with the same interface) in CI. Tests against the real CLI go behind the `realagent` build tag.
4. `sandbox-docker` (§13.2): read-only rootfs, non-root, cap-drop, seccomp, dedicated network, timeout, rlimits.
5. Egress proxy (§13.3): CONNECT proxy in the runner (or a sidecar container) with an allowlist, resolving special names.
6. `SandboxTemplate`: build and cache images by digest.
7. `data-seed` (§14): DB container on the sandbox network, load fixtures.
8. Conformance suites for `sandbox` and `harness`, run against process, docker and mock.
9. Extended demo: story 1 fails tests on the first attempt and is fixed in round 1 (scripted mock harness).

DoD:
- Inside the docker sandbox: `curl https://example.com` is blocked, and calling the allowlisted gateway succeeds (automated test).
- An agent modifying a file in `protectedPaths` fails the task with `protected_path_modified`.
- The demo shows `fixRounds = 1` in the report.

---

## M5 — Evidence and verification

**Goal:** a task → node → run attestation chain, verifiable offline.

Work:
1. `pkg/evidence`: DSSE (PAE per spec, with test vectors), in-toto Statement v1, the three predicates (§19.2), digest chain verification.
2. The runner signs task attestations with the runner key (the key is not mounted into the sandbox; a test checks that the key path is not inside any mount).
3. The server signs node attestations (when a node finishes) and run attestations (when a run finishes).
4. `EvidenceService`, `bloomery evidence export`, `bloomery verify` (offline, with optional commit checks against a local repo), marking `isolation: process` as low-assurance.
5. Signed audit checkpoints (§20). Migration revoking UPDATE/DELETE on `audit_log` from the application role.
6. ADR 0006.

DoD:
- After the demo, `bloomery verify bundle.json` reports valid. Changing 1 byte in the bundle reports invalid, pointing at exactly the modified envelope.
- `bloomery audit verify` detects a row edited directly in the DB (test uses a superuser).

---

## M6 — Budget, model gateway, events and webhooks

Work:
1. `pkg/plugin/gateway`. Plugins `gateway-passthrough` and `gateway-litellm` (virtual keys with `max_budget`, `models`, usage, revoke). LiteLLM tested with a fake HTTP server, plus an optional test against a real LiteLLM container.
2. Budget (§16.2): compute `remaining`, `blocked(budget)`, `RaiseBudget` (clamped by mandatory, audited, inbox item), roll costs up to the run.
3. Outbox dispatcher, CloudEvents (§21), `events-webhook` with `Bloomery-Signature` + retry/backoff + `webhook_deliveries`.
4. Inbound hooks: `/hooks/<provider>/<id>` → signal.
5. OTel traces across server → runner (§22.1).

DoD:
- Demo with a low node ceiling: the node becomes `blocked(budget)`, a `budget.exceeded` event reaches the test webhook, and after the owner raises the ceiling the run continues and completes.
- The webhook receives events with valid signatures. An endpoint failing 3 times is retried with the correct backoff.

---

## M7 — Foreach, branch integration, wait/CI, GitLab

Work:
1. `foreach` node (§8.2): spawn children, `maxParallel`, wait for all, `integrate` task (§18.1) with `onConflict: fail`.
2. `branch.moved` detection.
3. `scm-gitlab`: IssueToken, OpenMergeRequest, Comment, GetBranchHead, VerifyInboundWebhook (pipeline event → signal). Tested with a fake GitLab API. Optional real test (`GITLAB_URL`, `GITLAB_TOKEN`).
4. Comment the verification result on the MR once the run attestation exists.
5. Full demo per §29 (E2E).

DoD:
- Full E2E green. Add a merge-conflict scenario: the node fails with a list of conflicting files.
- Chaos test (randomly killing the server during e2e) gives a final result identical to an unkilled run.

---

## M8 — UI and OIDC

Work:
1. OIDC login (authorization code + PKCE), session cookie, personal API tokens.
2. UI (React + Vite, embedded in the binary):
   - Run list (filter by project/state).
   - Run detail: node graph colored by state (updated via `WatchRun`), task logs, artifacts, cost.
   - Inbox: approve, reject with comment, forms, raise budget.
   - Evidence: attestation chain, verify button.
   - Runners: list, status, revoke.
   - Metrics (§22.2).
   - Resource viewer (read-only, YAML).
3. `MetricsService` + SQL views.

DoD:
- The whole demo can be driven through the UI without the CLI.
- An admin without a job role does not see the approve button (and the API rejects it too).

---

## M9 — v0.1 finishing

Work:
1. Out-of-process plugins: `pkg/plugin/grpcadapter` for sandbox, harness, scm, signer, gateway. `PluginInstall` from OCI with cosign signature checks. An example external plugin (`examples/plugins/sandbox-echo`) passing conformance.
2. `artifact-s3`, docker-compose profile (§27.3) with LiteLLM and MinIO.
3. User documentation:
   - Quickstart
   - Writing workflows
   - Writing policies
   - Writing packs
   - Writing plugins
   - Operations (Postgres backup, key rotation, runner revocation)
4. Security review: go through the §28 threat model line by line, with a test or note for each mitigation.
5. Performance evaluation: 200 concurrent tasks with the mock harness on 1 Postgres, record numbers in `docs/perf.md`.
6. Release: multi-platform binaries, image, changelog, signed release.

DoD:
- A newcomer following the Quickstart runs the demo in ≤ 10 minutes.
- Every builtin plugin passes conformance. The sample external plugin passes conformance.

---

## Priority order when short on time

If cuts are needed, keep in this order: M0–M5 (core + evidence) → M7 (foreach/GitLab) → M6 → M8 → M9. **Never cut** the engine's crash/concurrency tests or the sandbox egress tests.
