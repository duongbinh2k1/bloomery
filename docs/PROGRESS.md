# Progress

Milestone status for `docs/en/IMPLEMENTATION_PLAN.md`. English only.

| Milestone | Status |
|---|---|
| M0 — Project skeleton | ✅ Done (2026-12-10) |
| M1 — Resource store, admission, policy | ✅ Done (2026-12-10) |
| M2 — Core engine | ✅ Done (2026-12-10) |
| M3 — Runner, process sandbox, mock harness, local SCM | ✅ Done (2026-12-10) |
| M4 — Verification loop, Claude Code harness, Docker sandbox, egress | ✅ Done (2026-12-11) |
| M5 — Evidence and verification | ✅ Done (2026-12-11) |
| M6 — Budget, model gateway, events and webhooks | ✅ Done (2026-12-11) |
| M7 — Foreach, branch integration, wait/CI, GitLab | ✅ Done (2026-12-11) |
| M8 — UI and OIDC | ✅ Done (2026-12-11) |
| M9 — v0.1 finishing | ✅ Done (2026-12-11) |

---

## After v0.1: closing gaps between DESIGN and the code (2026-12-23)

Six BACKLOG rows (removed), found when the backlog was checked against the code.

- `pkg/schema` is the one place that compiles JSON Schemas (kinds, forms, artifact contracts,
  run inputs, outputs). External `$ref`s are refused; the old code read `file://`.
- Outputs of agent and script tasks are held to `outputsSchema` (`outputs_invalid`), and every
  agent is shown the schema (DESIGN §15.3, ADR 0074 update).
- Run inputs are checked against their declared types at start, subflow inputs when rendered.
- GitLab webhooks are deduplicated by `Idempotency-Key` (ADR 0056 update).
- ADR 0080: `blocked(policy)` is dropped from DESIGN, since a run's policy is frozen; run start
  refuses node and foreach template policies that violate the layers above.
- ADR 0081: the runner removes mirrors and built templates unused for `cacheRetention`.
- Tests: unit and integration tests for each; the main branches were mutation-checked. The docker
  sandbox suite (`-tags docker`) passed on podman 5.5.1, `RemoveTemplate` included.

## After v0.1: optional sandbox templates (2026-12-17)

BACKLOG item "Optional sandbox templates in pack workflows" (removed) and ADR 0079.

- `sandboxOptional: true` on an `agent` or `script` node: admission skips the reference, run
  start freezes the template if the project sees it and otherwise records a warning, and the
  JobSpec then has no template (the runner's default). The `starter` (1.2.0) and
  `starter-quality` (1.1.0) agents name `toolchain` this way.
- Tests: reconciler cases (missing optional → default sandbox, present → its image and
  isolation), validation (no `sandbox`, wrong node type), `TestOptionalSandboxTemplate`
  (integration: warning and default, then the template frozen once defined, a required one still
  refused). Each of four mutations (admission, run start, JobSpec, warning) fails a test.

## After v0.1: real repositories, goose and Copilot, one clock (2026-12-16)

BACKLOG items "Run the starter pack with a real agent" and "Verify the example `cli` profiles
against real CLIs"; ADR 0078, ADR 0032 update.

- `examples/real-run/oss`: `fix-issue` on python-tabulate (open issue #354) and `upgrade-deps` on
  wade (gulp 3). tabulate's fix passed all 324 tests with no fix round; wade's upgrade passed its
  16 tests. They found three runner bugs, fixed with tests (each mutation-checked): staging
  failed under a `.gitignore` that ignores dotfiles (ADR 0078), the agent committed
  `node_modules` (system prompt, ADR 0078), and a lockfile line was taken for a password
  (Betterleaks fix backported, ADR 0032). The review round on tabulate and the wade rerun stopped
  when the model account ran out of credit (HTTP 402, reported as `harness_failed`).
- The engine's one clock (ADR 0010) was broken by the server's: immediate wakeups and leases
  were stamped with it. Found when Postgres's VM fell an hour behind and every new run waited an
  hour. Wakeups, leases and heartbeats now use the database's `now()`;
  `TestStartRunWithServerClockAhead`, `TestLeaseRunsOnTheDatabaseClock` (server an hour ahead
  and behind).
- goose 1.63.0 and Copilot CLI 1.0.127 profiles with recorded output, replay tests and
  `realagent` tests (a task and a $0-capped key) run in `Containerfile.cli`'s image.
- A local model (gpt-oss-20b on llama.cpp, RTX 5060 Ti) behind the same gateway with no code
  change; LiteLLM must route it as `hosted_vllm/`. No wade run finished on it (see BACKLOG).

## After v0.1: starter pack library (2026-12-13)

BACKLOG item "Starter pack library" and ADR 0075.

- Three packs in `examples/starters/`, grouped by what a project supplies: `starter` 1.1.0
  adds `refresh-docs` (source and build files protected) and `migrate-framework` (plan with
  steps as outputs, approval, build with verify); `starter-quality` has `raise-test-coverage`
  (requires the project's `coverage` check; a gate on the attested changes sends non-test
  edits to `scope-review`) and `fix-scanner-finding` (requires `scan`, scanner settings
  protected, issue label `bloomery-finding`); `starter-review` has `review-mr` (read tools,
  findings under an `outputsSchema`, confirmed by a reviewer, posted with `scm.comment`).
- Real runs on `examples/real-run/starters` (claude-code on DeepSeek behind LiteLLM): each new
  workflow succeeded after review, $0.018 to $0.082 a run, every agent task green on its first
  round. Tuned after a run: `review-mr` no longer protects `**/*.md` (it matched the harness's
  `CLAUDE.md`), and `migrate-framework` leaves problems outside the plan alone (a first run also
  fixed an unrelated vet finding). Total spend $0.27.
- Tests: `TestStarterPackEndToEnd` runs all seven workflows with the mock agent through their
  reviews and checks the merge requests and the review comment;
  `TestStarterCoverageRoutesNonTestChanges`, `TestStarterCoverageRequiresTheCheck`;
  `TestRealRunStartersExampleApplies` admits the three packs with the fixture projects and
  checks the node layers.

```
gofmt -l cmd internal pkg runner plugins conformance examples   (empty)
make lint              PASS (0 issues)
go vet -tags 'integration docker realagent' ./...   PASS
make test              PASS
make test-integration  PASS (cmd/bloomery 282 s; a first run under load hit go test's 10-minute timeout)
make generate-check    PASS
make site              PASS
```

## After v0.1: starter pack with a real agent, budget stop (2026-12-13)

BACKLOG item "Run the starter pack with a real agent" and ADR 0073.

- `examples/real-run/starters`: `fix-issue` on a Python project and `upgrade-deps` on a Go
  project with internal modules behind an offline module proxy, claude-code on DeepSeek behind
  LiteLLM in podman sandboxes. Five real runs, all succeeded after review ($0.012 to $0.043
  each, numbers in the example's README). The first `upgrade-deps` missed a `/v2` module; the
  pack's prompt now asks for majors under a new name (pack 1.0.1), and the next run found it
  unprompted.
- Budget stop, confirmed with a real run before the fix: a node ceiling of $0.004, LiteLLM
  refused Claude Code's second call (422 `budget_exceeded`), the CLI exited 1, and the run
  **failed** with a recorded cost of $0.00 (usage settles later). After ADR 0073 the same run
  blocked (`budget exhausted (the model gateway refused a call)`), `inbox raise-budget --usd
  0.30` started attempt 2, and the run succeeded ($0.035 in all).
- Tests: reconciler table cases (refusal blocks even below the ceiling, recorded exhaustion
  blocks, budget left or no ceiling or a script still fails, a raise enqueues attempt 2 with
  key `<run>/<node>/2`); the property test now gives agent tasks costs and refusals, raises
  ceilings and checks idempotency keys are never reused (it fails when the attempt number is not
  incremented); `TestBudgetRefusedTaskBlocksAndRaiseRetries` (integration); the runner maps
  `BudgetExceeded` to `budget_exceeded`; the claude-code fake CLI replays the real refusal;
  the field crosses the plugin protocol (`TestBudgetRefusalOverGRPC`).

```
make lint              PASS (0 issues)
make test              PASS
make test-integration  PASS
```

Not run: `make generate-check` and `make site` need the network (buf's remote TypeScript
plugin, `pnpm install`); the plugin protocol code was regenerated with the local
`buf.gen.plugin.yaml` template.

---

## M9 — v0.1 finishing

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Out-of-process plugins | `pkg/plugin/grpcadapter` (hashicorp/go-plugin, gRPC, AutoMTLS, minimal child environment) for sandbox, harness, scm, signer and gateway; sentinel errors survive the wire; a harness reaches its sandbox through a broker connection. `pkg/pluginhost` opens builtins or external plugins by name. Every builtin of these interfaces also runs its conformance suite over gRPC. `examples/plugins/sandbox-echo` passes the sandbox suite (ADR 0023). Also fixed a race in `bloomery demo`'s output (`ad9b6ba`) | `4ba7afe` |
| 2 | OCI + cosign | `bloomery plugin push` (one manifest, `plugin.yaml` config blob, one layer per platform) and `plugin verify`; hosts pin the digest, verify a cosign signature with configured keys and check the interface before running anything; `PluginInstall` resources loaded at server start when `pluginTrust.publicKeys` is set; runners declare OCI plugins in runner.yaml (ADR 0024) | `60054d3` |
| 3 | `artifact-s3` + compose | S3 store (minio-go, credentials from env, streamed multipart, size + SHA-256) passing the artifact suite against an in-memory S3; root `Dockerfile` (UI embedded); `deploy/compose` with PostgreSQL, server, runner, LiteLLM, MinIO and one-shot init services; `bloomery users init`, `bloomery dev seed`; CI builds the image and validates the compose file | `07edc8a` |
| 4 | Performance | `make perf`: 200 concurrent runs on one PostgreSQL; found server-side actions running on a single worker (queue p50 9 s) and made them concurrent (`ActionWorkers`, default 16; queue p50 246 ms). Numbers in `docs/perf.md` | `64c6a76` |
| 5 | Security review | `docs/security-review.md` maps every §28 row and mandatory rule to tests. Found and fixed: replayed inbound webhooks signaled runs again (now deduplicated by `InboundEvent.DeliveryID`, migration 0013); added `TestLeaseHonoursIsolation`. Gaps recorded: SCM token revocation, WORM export, microVM, process rlimits | `31b8fdd` |
| 6 | User docs | Quickstart, workflows, policies, packs, plugins, operations in `docs/en/guide` and `docs/vi/guide`; `README.md`. Following the Quickstart found that `dev --demo` with the default relative `--dir` put the demo repository in the wrong place (`30a4b16`) | `be0816d` |
| 7 | Release | `make release` (linux/darwin × amd64/arm64, SHA256SUMS); tag workflow publishing archives with CHANGELOG notes, keyless cosign signatures for checksums and a multi-arch ghcr.io image; CI job for the docker sandbox suite; `CHANGELOG.md` | `7643eaf` |

Design notes (DESIGN updated in en + vi): §6 (`PluginInstall.env`), §21 (inbound delivery ids), §23.2–23.4 (plugin protocol, distribution and conformance as built), §27.1 (`plugins`, `pluginTrust`), §27.3 (compose as built), §28 (pointer to the review). ADR 0023, 0024. BACKLOG: keyless plugin signatures, runners loading `PluginInstall`, plugin reload, compose end to end in CI, SCM token revocation, Windows.

Coverage (unit + integration + conformance): pkg/plugin/grpcadapter 78.0%, pkg/pluginhost 76.7%, plugins/artifact-s3 77.8%, internal/runnerapi 75.3%, internal/runs 64.0%; 73.0% across these packages.

### DoD check

**1. A newcomer following the Quickstart runs the demo in ≤ 10 minutes.** ✅
Followed `docs/en/guide/quickstart.md` as written:
- build from a cold Go build cache (modules already downloaded): `go build ./cmd/bloomery` 14 s; the embedded PostgreSQL download is about 10 MB once;
- `./bin/bloomery demo`: the whole reference flow in about 4 s, ending with offline evidence verification;
- `./bin/bloomery dev --demo` in a fresh directory, then the Quickstart's commands — `run start` as alice, `inbox list`/`inbox approve … review` as bob, `run signal … ci.pipeline.succeeded`, `run watch`, `evidence export`, `verify`, `audit verify` — 4.8 s from start to a succeeded run with verified evidence and an intact audit chain (42 entries).
The first attempt failed (`REFERENCE_NOT_FOUND` on the demo repository); fixed in `30a4b16` with `TestDemoRepoRelativeDir`, then the run above passed. Not covered: a machine without Go installed, and `make web` (needs Node; the UI was checked in M8).

**2. Every builtin plugin passes conformance; the sample external plugin passes conformance.** ✅
```
$ go test -count=1 -race ./conformance/...
ok  conformance/artifact  (fs, s3)
ok  conformance/events    (webhook)
ok  conformance/gateway   (litellm, passthrough; each also over gRPC)
ok  conformance/harness   (claude-code, mock; each also over gRPC)
ok  conformance/sandbox   (process, also over gRPC; TestExternalPlugin: examples/plugins/sandbox-echo, 8/8 subtests)
ok  conformance/scm       (gitlab, local; each also over gRPC)
ok  conformance/signer    (file, also over gRPC)
```
The `docker` sandbox suite needs Docker (tag `docker`): it passed in M4, and CI now runs it on every push (`docker` job). `action` and `data` builtins have no interface suite (DESIGN §23.4 lists the suites).

Final run:
```
$ make lint && make test && make test-integration && make generate-check
0 issues.
(all packages ok)
$ make perf
200 runs, all succeeded in 27 s (7.4 runs/s)
$ make release VERSION=v0.1.0-rc.local
4 archives + SHA256SUMS; bloomery v0.1.0-rc.local (go1.26.0, darwin/arm64)
```

---

## M8 — UI and OIDC

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | OIDC, sessions, API tokens | Authorization code + PKCE + nonce under `/auth/` (`coreos/go-oidc`), server-side sessions in an HttpOnly SameSite=Lax cookie (digest stored, 12h), personal tokens `blp_…` (digest stored, 30 days, at most 365, owner-only list and revoke) next to users-file tokens. Cookies authenticate only POSTs with an API content type and a matching `Origin`. `AuthService`: `WhoAmI`, `Create/List/RevokeAPIToken`; `auth.tokenLogin` for development. Audit + events for every credential change (migration 0010, ADR 0021). Tested against an in-memory OIDC provider | `6151db1` |
| 2 | API for the UI | `InboxService.SubmitForm` (values checked against the node's JSON Schema, become `outputs.form`; plain `Approve` refused on form nodes; inbox items of kind `form` carry the schema; migration 0011), `RunService.ListTasks`, `GetTaskLogs` (paged by seq), `Run.graph` (frozen nodes and edges) | `72c7be5` |
| 3 | `MetricsService` + SQL views | `ProcessMetrics` over `metric_runs` / `metric_node_groups` (migration 0012) with project/workflow/pack/time filters; accepted runs from merged MRs (`scm.InboundEvent.MergedMR`, GitLab merge request hooks, `dev.bloomery.mr.merged`); snapshots freeze pack names; project metrics need read access, org-wide org-admin (ADR 0022) | `ccc78bc` |
| 4 | UI | React + Vite + Connect-ES in `web/`, `make web` → `internal/webui/dist`, embedded and served on non-API GET paths with a strict CSP (no inline scripts, no framing). Runs (filters, start), run detail (graph colored by state over `WatchRun`, nodes/outputs, tasks + logs, artifacts, evidence verify/export, signals, cancel), inbox (approve, reject with comment, forms, raise budget), metrics, runners (status, revoke, join tokens), read-only resources. `bloomery dev --demo`. CI job builds and type-checks the UI | `f985f63` |

Design notes (DESIGN updated in en + vi): §11.1 (sessions, tokens, OIDC as built), §8.2 (`human` forms), §18 (merged MR events), §22.2 (metrics as built), §24 (`AuthService`, `ListTasks`, `GetTaskLogs`), §25 (`dev --demo`), §27.1 (auth config), tech stack and layout rows for the embedded UI. ADR 0021, 0022. BACKLOG: OIDC group mapping, browser e2e tests, merged-MR events from `scm-local`, a tokens page in the UI.

Coverage (unit + integration): internal/authn 76.5% (with the cmd/bloomery OIDC tests), internal/metrics 94.1%, internal/webui 88.2%, internal/runs 65.5%, internal/engine 84.3%, plugins/scm-gitlab 85.6%; UI logic (graph layout, schema forms, formatting): 6 vitest tests.

### DoD check

**1. The whole demo can be driven through the UI without the CLI.** ✅
Checked in the built-in browser against `./bin/bloomery dev --demo` (fresh data directory, UI built with `make web`):
- signed in as `alice` with a token from the generated users file (token sign-in → session cookie);
- Runs → *Start a run* → `greet` / `demo`: the run page opened, the graph showed `design` and `check` succeeded and `review` waiting for approval, *Tasks & logs* showed the design task's log and commit;
- signed out, signed in as `bob` (job role `Reviewer`): the inbox listed *Approve review* (0 of 1 approvals); *Approve*;
- the run page showed `stories` (foreach over 2 items, story 0 fixed in verify round 1), integrate and `test` succeed and `ci` waiting for a signal; *Signal* tab → `ci.pipeline.succeeded` → `open-mr` ran and the run **succeeded** (1m 15s, $0.04);
- *Evidence* → *Verify evidence*: "✓ Evidence verified", 15 attestations (5 task, 9 node, 1 run);
- *Metrics* for `greet`: first-pass 100% (n=3), auto rate 100% (n=8), approval wait 54s, lead time 1m 15s; *Resources* showed the project's YAML; *Runners* (as admin) listed `dev-runner` online.
No CSP violations or script errors in the console (only the expected 401s before sign-in). After a server restart the session cookie still worked (sessions live in Postgres).

**2. An admin without the job role does not see the approve button, and the API rejects it too.** ✅
Signed in as `admin` (org-admin and project owner, no `Reviewer` job role) while `review` was waiting: the inbox said "Nothing is waiting on you" and the run page offered no decision. A direct call from that browser session:
```
POST /bloomery.v1.InboxService/Approve {"runId":"325a0a78-…","nodeKey":"review"}
→ 403 permission_denied: admin does not hold job role "Reviewer" required to decide review
```
The same rule is covered by `TestPairApprovalAndSeparationOfDuties` (inbox filtered by job role and separation of duties; `Approve` rejected).

Final run:
```
$ make lint && make test && make test-integration && make generate-check
0 issues.
(all packages ok)
$ make web
Tests  6 passed (6)
✓ built
```

---

## M7 — Foreach, branch integration, wait/CI, GitLab

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Foreach + integrate | `foreach` evaluates items once (≤100), spawns one child per item (pending beyond `maxParallel`, promoted as others finish) running its template with `item`/`index`; once all succeeded an `integrate` task merges the children's branches into the run branch in item order (`--no-ff`, on the runner, no sandbox, never forced). A conflict aborts, pushes nothing and fails the node and run with `merge_conflict` listing the files. Child branches are siblings of the run branch (ADR 0020). Children are in the API (`itemIndex`, `parentId`), named `<key>#<visit>[i]` in evidence, scripted per item by the mock harness; the property test drives runs through a foreach | `102d345` |
| 2 | `branch.moved` | The integrate task (runner) and `scm.openMergeRequest` (server, `GetBranchHead`) compare the default branch with the base commit, report `outputs.baseMoved`, and the server emits `dev.bloomery.branch.moved`. `spec.onBaseMoved: ignore` (default) or `fail` (`base_moved`); `rebase` in BACKLOG | `4a55bc8` |
| 3 | `scm-gitlab` | REST v4: branch heads, merge requests (idempotency key as a hidden marker in the description), notes, project access tokens per lease (`tokenMode: projectToken`) or the service token; `X-Gitlab-Token` webhooks, finished pipelines → `ci.pipeline.succeeded|failed` with `{ref, sha, pipelineId, status}`, other verified events → `ErrIgnoredEvent` (202). Secrets only from `tokenEnv`/`webhookSecretEnv`. In-memory fake `gitlabtest` (now in the scm conformance suite); `TestRealGitLab` opt-in via `GITLAB_URL`, `GITLAB_TOKEN`, `GITLAB_TEST_PROJECT`. The runner hands git its token as HTTP Basic | `d9a176e` |
| 4 | MR verification comment | A server loop claims merge requests whose run attestation exists (`FOR UPDATE SKIP LOCKED`, migration 0009), verifies the bundle with the server's keys, comments the verdict, and records audit `mr.comment` + `dev.bloomery.mr.verification_commented` in the same transaction (at least once) | `0644f59` |
| 5 | Full §29 demo, chaos | Demo: design → gate → review → foreach over 2 stories (story 0 fixed in verify round 1) → integrate → test → wait for `ci.pipeline.succeeded` → local MR, then offline evidence check, audit chain check and the MR comment. `TestChaosServerKills` / `make test-chaos`. The chaos test found that an artifact upload meeting a restarting server failed the task; transient server errors are now retried (`ead9ede`) | `5c92647` |

Design notes (DESIGN updated in en + vi): §8.2 (foreach as built), §18.1 (child branch names, integrate, base drift), §18.2 (gitlab as built, MR comment), §21 (`branch.moved`, `mr.verification_commented`), §29 (demo and chaos as built). ADR 0020. BACKLOG: delete child branches after integration, `onConflict: agentFix`, `onBaseMoved: rebase`.

Coverage (package tests, unit + integration): internal/engine 84.3%, plugins/scm-gitlab 85.4%, internal/runnerapi 75.9%, internal/runs 62.0%, runner 57.4% (runner and runs are mostly exercised by the cmd/bloomery e2e tests, which package coverage does not count).

### DoD check

**1. Full E2E green; a merge-conflict scenario fails the node with the list of conflicting files.** ✅
```
$ ./bin/bloomery demo
…
    stories    running
    stories[0] running
    stories[1] running
    stories[1] succeeded
    stories[0] succeeded
    stories    succeeded
    test       succeeded
    ci         waiting_signal
    ci         ci.pipeline.succeeded sent for f0869e3fba1f (as a CI pipeline would)
    ci         succeeded
    open-mr    succeeded
✓ run 75c018db-619d-4122-a282-c2fa5a92101e succeeded in 3.6s
  verify (stories[0]) passed, fixRounds = 1: build skipped, test passed, contract skipped
  merge request !1 "Add farewell() and shout()": bloomery/run-75c018db619d → main
    comment: ✅ Bloomery evidence verified for run `75c018db-…` (outcome: succeeded).
  evidence valid: 15 attestations, 5 task low-assurance (process sandbox): bloomery verify …/evidence.json
  audit chain ok: 42 entries
```
`TestDemo` asserts the flow, five task commits (design, story 0 attempt and fix, story 1, the integration merge), both stories' code on the branch, `fixRounds = 1`, the MR and its verification comment, 15 attestations (5 task, 9 node, 1 run) verifying offline with `bloomery verify`, single-byte tampering reported on exactly that envelope, and `audit verify` ok.
```
$ go test -tags integration ./cmd/bloomery -run 'TestForeach|TestOpenMRBaseMoved|TestInboundHook' -v
--- PASS: TestForeachIntegrates (3.38s)
--- PASS: TestForeachMergeConflict (2.89s)
--- PASS: TestForeachBaseMoved (10.07s)
--- PASS: TestOpenMRBaseMoved (3.68s)
--- PASS: TestInboundHookSignalsRuns (1.35s)
```
`TestForeachMergeConflict`: two stories edit `shared.txt`; the run fails at node `build` with code `merge_conflict` and a message naming `shared.txt` and the branch, and the run branch is not moved.

**2. Chaos: randomly killing the server during e2e gives a final result identical to an unkilled run.** ✅
```
$ BLOOMERY_CHAOS_KILLS=10 go test -tags integration -count=15 ./cmd/bloomery -run TestChaosServerKills
ok  	github.com/duongbinh2k1/bloomery/cmd/bloomery	204.344s
```
The server runs as a subprocess and is SIGKILLed and restarted at random moments (up to 10 times, at least once per run); the outcome is compared with an unkilled run of the same workflow: run and node statuses, the run branch tree, task commits, merge requests and their comment, evidence counts and validity, audit chain. Before `ead9ede`, 2 of 12 runs failed (`upload docs/plan.md: unavailable`).

Final run:
```
make lint              PASS (0 issues)
make test              PASS
make test-integration  PASS
make build             PASS
```

---

## M6 — Budget, model gateway, events and webhooks

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Gateway | `pkg/plugin/gateway` (IssueKey, Usage, RevokeKey, `AuthoritativeUsage`) with conformance tests; `gateway-passthrough` (default) and `gateway-litellm` (`/key/generate`, `/key/info`, `/key/delete`, tested against a fake LiteLLM server). One virtual key per lease, capped at the JobSpec's `budget.maxUsd`, sent in lease credentials outside the digest; only its id is stored (migration 0007); revoked on re-lease and after CompleteTask; authoritative gateway spend replaces the harness cost | `6fc5552` |
| 2 | Budget | `remaining = min(nodeCap − nodeCost, runCap − runCost)`, node cost summed over visits; agent nodes with nothing left go `blocked(budget_exceeded)` and emit `budget.exceeded`; cost roll-up to node, run and parent runs; `RaiseBudget` (project owners; refused above mandatory; audited; `budget.raised`; unblocks); inbox items of kind `budget`; `bloomery inbox raise-budget` | `d4c4c9d` |
| 3 | Events | `pkg/plugin/events` (CloudEvents 1.0) with conformance tests; `events-webhook` signs `Bloomery-Signature`; outbox dispatcher fans out into `webhook_deliveries` (migration 0008) and retries with exponential backoff + jitter up to 24h; `bloomery events deliveries|redeliver` | `e83e1da` |
| 4 | Inbound hooks | `POST /hooks/<provider>/<project>`, verified by the SCM plugin, signals running runs on the event's branch | `55cc3bf` |
| 5 | OTel traces | One trace per run, derived span ids; server emits run/node/task spans, the runner parents `runner.task`, `sandbox.create`, `harness.run`, `verify.check`, `artifacts.upload` to the task span through the JobSpec's `trace.traceparent`; OTLP/HTTP export when `telemetry.otlpEndpoint` is set | `498c049` |
| 6 | Demo budget scenario, ADR 0019 | `bloomery demo --node-budget 0.01`: a local webhook verifies signatures, the reviewer rejects once, the rework is blocked, the owner raises the ceiling | this commit |

Design notes (DESIGN updated in en + vi): §16.1 and §16.2 (gateway keys, budget, RaiseBudget), §21 (delivery, retries, inbound), §22.1 (derived trace ids), §27.1 (`gateway`, `eventSinks`, `events`, `telemetry`). The demo workflow's review gained `onReject: {goto: implement, maxRejects: 1}`; the plain demo still approves the first time.

Coverage (unit + integration): internal/engine 84.6%, internal/outbox 86.4%, pkg/telemetry 87.5%, plugins/events-webhook 93.9%, plugins/gateway-litellm 77.8%, internal/runs 67.4% (most of its remaining gaps predate M6).

### DoD check

**1. Demo with a low node ceiling: the node becomes `blocked(budget)`, `budget.exceeded` reaches the test webhook, and after the owner raises the ceiling the run continues to completion.** ✅
```
$ ./bin/bloomery demo --node-budget 0.01
…
    implement succeeded
    check     succeeded
    review    waiting_approval
    review    rejected by bob (automatically)
    webhook   dev.bloomery.budget.exceeded (signature ok)
    review    rejected
    implement blocked
    webhook   dev.bloomery.budget.raised (signature ok)
    implement ceiling raised to $1.01 by admin (project owner)
    implement running
    implement succeeded
    …
    open-mr   succeeded
✓ run f7b4eb9f-4123-4e64-b510-95c6e7f2b2bd succeeded in 2.8s
```
The mock agent spends $0.015 a visit, so the first visit runs under the $0.01 cap and the rework is blocked. `TestDemoBudget` asserts the order (blocked before the raise), the two signed events on the webhook, and success. `TestBudgetBlocksAndRaiseUnblocks` (internal/runs) covers the refusal above mandatory, non-owners, no-op raises, and unblocking.

**2. The webhook receives events with valid signatures; an endpoint failing 3 times is retried with correct backoff.** ✅
```
$ go test -tags integration ./internal/outbox -run 'TestWebhookRetriesWithBackoff|TestWebhookGivesUpAndRedelivers' -v
--- PASS: TestWebhookRetriesWithBackoff (2.42s)
--- PASS: TestWebhookGivesUpAndRedelivers (1.16s)
```
The receiver verifies every signature, fails the first three attempts, and checks the gaps between attempts are 200, 400 and 800 ms (base 200 ms, jitter off), within 300 ms. The event type filter leaves the unmatched event without a delivery. `TestEventsCLI` lists deliveries and redelivers one through the CLI; `TestDeliver` (events-webhook) covers 408/429/5xx as retryable and other 4xx and redirects as permanent.

Final run:
```
make lint              PASS (0 issues)
make test              PASS
make test-integration  PASS
make build             PASS
```

---

## M5 — Evidence and verification

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | `pkg/evidence` | DSSE (PAE with the spec's vector), in-toto Statement v1, task/node/run predicates, bundle format, `Verify`: signatures (Ed25519, ECDSA), signer roles, signed ids vs locators, run → node → task digest chain, optional commit lookup, low-assurance for process isolation. A damaged entry (bad signature, undecodable, JSON syntax error) is reported alone | `52dffc2` |
| 2 | Runner task attestations | Signed with the runner key outside the sandbox (existing key-not-in-mount test) and sent with `CompleteTask`; the server refuses results without an attestation signed by the runner's registered key that matches lease and result, and stores it in the completion transaction. Migration 0005 | `a6f8a01` |
| 3 | Server node/run attestations | `internal/attest` via an `engine.Attester` hook, in the transaction that finishes the node or run; `signer` in server.yaml (default file key under `.bloomery/`), keys kept in `server_keys` | `6ba6890` |
| 4 | EvidenceService and CLI | `GetAttestations`, `ExportBundle`, `VerifyRun`; `bloomery evidence export|verify-run`, `bloomery verify` (offline, `--trust`, `--repo`, `--json`); the demo writes and verifies `evidence.json` | `484615b` |
| 5 | Audit | Signed checkpoints (DSSE) per org at start and every `audit.checkpointInterval`; `audit verify` checks them, catching re-hashed or truncated tails. Migration 0006: `UPDATE/DELETE/TRUNCATE` revoked and refused by triggers on `audit_log` and `audit_checkpoints` | `cb35f0d` |
| 6 | ADR 0006 | DSSE + in-toto, chain by payload digest, signer roles, server-run actions attested through the run | this commit |

Design notes (DESIGN updated in en + vi): §19.5 (chain, bundle, server-side checks, CLI), §20 (checkpoints, append-only), §27.1 (`signer`, `audit`). Node subjects carry the visit (`<key>#<visit>`). Server-run actions (open-mr) have no task attestation; the merge request is a run subject.

Found while working: a server signing key generated by an integration test (`cmd/bloomery/.bloomery/server-key.pem`) had been committed in two unpushed M5 commits. History was rewritten before any push (the key never left this machine), test servers now keep keys in a temp dir, and `*.pem` is ignored.

Coverage (unit + integration, demo included): pkg/evidence 93.0%, internal/attest 81.5%, internal/audit 77.9%, internal/runnerapi 79.1%, runner 81.2%; 81.8% across these packages.

### DoD check

**1. After the demo, `bloomery verify bundle.json` reports valid; changing 1 byte reports invalid, pointing at exactly the modified envelope.** ✅
```
$ ./bin/bloomery demo --keep
…
  evidence valid: 8 attestations, 2 task low-assurance (process sandbox): bloomery verify …/evidence.json
$ ./bin/bloomery verify …/evidence.json --repo …/demo-repo.git
✓ evidence valid: run c73a54ea-5137-43e3-9274-6c49b79849df, 8 attestations (2 task, 5 node, 1 run)
$ ./bin/bloomery verify …/tampered.json        # one base64 character of attestations[4] changed
✗ evidence INVALID: run c73a54ea-5137-43e3-9274-6c49b79849df
  attestations[4] (node review#1): signature: signature by key adb1ad34… is invalid
error: evidence bundle is invalid                # exit status 1
```
`TestDemo` changes one byte in every envelope's payload in turn and requires exactly that entry to be the only invalid one; `pkg/evidence` tests do the same for signatures, renamed keys and JSON syntax errors.

**2. `bloomery audit verify` detects a row edited directly in the DB (test uses a superuser).** ✅
```
$ go test -tags integration ./cmd/bloomery -run TestAuditVerifyDetectsEditedRow -v
--- PASS: TestAuditVerifyDetectsEditedRow (1.03s)
```
The plain UPDATE is refused (`audit_log is append-only`); the superuser sets `session_replication_role = replica`, edits `actor`, and `bloomery audit verify` fails with `audit chain broken at entry N: hash does not match the entry's content`. `TestCheckpointsCatchRewrittenAndTruncatedChains` covers a re-hashed tail and a deleted tail.

Final run:
```
make lint              PASS (0 issues)
make test              PASS
make test-integration  PASS
make build             PASS
generated code         Go and sqlc regenerate identically (buf with local plugins, sqlc diff)
```

### Not verified locally
- `make generate-check` itself: the BSR rate-limited the remote TypeScript plugin during the final run. The TS files were produced by a successful `make generate` after the last proto change.
- Checkpoints are verified against keys in `server_keys`; pinning the key outside the database (WORM via an EventSink) comes with M6.

---

## M4 — Verification loop, Claude Code harness, Docker sandbox, egress

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Verify loop | Runner runs build → test → contract → requiredChecks after the agent; failures go back to the agent with `Harness.Resume` up to `maxFixRounds`; `verify-report.json` artifact (also for failed tasks); artifact contract (required headings, JSON Schema); protected paths checked every round, fail closed (`protected_path_modified`). `RunService.ListArtifacts/GetArtifact`. ADR 0013 | `bff4365` |
| 2 | `claude-code` harness | `claude -p --output-format json` with prompt on stdin, `--resume`, per-sandbox `CLAUDE_CONFIG_DIR` under `.bloomery/harness`, allowed tools, MCP config; tested against a fake CLI (conformance) and a real one (tag `realagent`). ADR 0014 | `ad6aa8e` |
| 3 | `docker` sandbox | docker/podman CLI; read-only root, cap-drop ALL, no-new-privileges, non-root uid, tmpfs, pids/nofile limits, env via 0600 env file, process-group kill on timeout. ADR 0015 | `70df1a6` |
| 4 | Egress | `pkg/egress` CONNECT/HTTP proxy with host:port allowlist run by `bloomery egress-proxy` as a locked-down sidecar; per-sandbox `--internal` network; runner resolves `gateway`, `git`, `registry`. ADR 0016 | `4f6e2e9` |
| 5 | SandboxTemplate | Optional `sandbox.TemplateBuilder`; docker bakes setup into `localhost/bloomery-template:<digest>` and reuses it. ADR 0017 | `4cfa037` |
| 6 | DataProvider | `data.Provider` with `none`, `seed`; optional `sandbox.Attacher`; seed runs the DB on the sandbox network as `db`, loads fixtures via the init directory, waits until it listens; commands get connection env. ADR 0018 | `92c80f7` |
| 7 | Demo | `bloomery demo` now runs verify on `implement`: first attempt fails the test, one fix round, report printed | `bff4365` |

Design decisions (DESIGN updated in en + vi): §13.2–13.4, §14, §15.2, §17.1, §23 (Resume signature, `StateDir`, `TemplateBuilder`, `Attacher`), §27.2 (runner `sandbox`, `egressNames`, `harnessConfig`). Deferred to `docs/BACKLOG.md`: sandbox `diskMB`, non-HTTP egress, template pruning, skills/MCP delivery details.

Bugs the tests found and fixed: a `Resume` error was shadowed and ignored by the verify loop (`TestVerifyResumeErrorFailsTask`); podman broke when `HOME` was forwarded by name (env file instead); the first exec could race container start (readiness wait); the egress proxy had no upstream DNS on podman's default network (user-defined outbound network, create → connect → start).

Coverage (unit + integration + docker, conformance and demo included): runner 81.0%, sandbox-docker 78.1%, egress 74.6%, data-seed 93.2%, harness-claudecode 90.9%, harness-mock 90.2%; 81.6% of statements across these packages.

### DoD check

**1. Inside the docker sandbox, `curl https://example.com` is blocked and the allowlisted gateway answers (automated test).** ✅
```
$ go test -count=1 -tags docker ./plugins/sandbox-docker -run TestEgressAllowlist -v
--- PASS: TestEgressAllowlist (13.87s)
```
The test checks: 403 from the proxy for `https://example.com`, no route for a direct connection, `200` from a fake gateway on the outbound network that is in the allowlist (podman 5.5, arm64).

**2. An agent modifying a file in `protectedPaths` fails the task with `protected_path_modified`.** ✅
```
$ go test -count=1 -race ./runner -run TestProtectedPath -v
--- PASS: TestProtectedPathModified (0.00s)
```
The agent loop sees a modified protected file and fails with `protected_path_modified`, naming only that file; without a change lister it fails closed. A failing agent loop ends the task before commit and push.

**3. The demo shows `fixRounds = 1` in the report.** ✅
```
$ make build && ./bin/bloomery demo
…
✓ run ebe9644b-d49d-4e00-b378-f9ce2dfb7024 succeeded in 2.1s
  branch bloomery/run-ebe9644bd49d at f2d57b511a0b9f37225c54a7110113297628e9c8
  verify (implement) passed, fixRounds = 1: build skipped, test passed, contract passed
  merge request !1 "Add farewell()": bloomery/run-ebe9644bd49d → main
```
`TestDemo` asserts `FixRounds == 1`.

Final run:
```
make lint                                   PASS (0 issues)
make test                                   PASS
make test-integration                       PASS
go test -tags docker ./plugins/... ./conformance/sandbox  PASS
make generate-check                         PASS
```

### Not verified locally
- Docker Engine (only podman 5.5 here); CI has no docker-tag job yet.
- The real Claude Code CLI (`realagent` tag) was not run: no API key in this environment.

---

## M3 — Runner, process sandbox, mock harness, local SCM

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Plugin interfaces | `pkg/plugin/{sandbox,harness,scm,signer,artifact,action}` with a typed builtin registry (`plugin.Registry[T]`, strict config decode); conformance suites in `conformance/` run every builtin | `531c769` |
| 2 | Builtin plugins | `sandbox-process` (temp root, clean env, process-group kill, path escape checks), `harness-mock` (script from `.bloomery/mock.yaml`), `scm-local` (bare repos, MR records under the git dir), `signer-file` (Ed25519, 0600), `artifact-fs`, `action-scm` (`scm.openMergeRequest`, `scm.comment`) | `b614789`, `8c7fe47` |
| 3 | RunnerService | Register (single-use join token → `blr_` credential, both stored as sha256), LeaseTask (long-poll ≤ 30 s, harness/isolation matching, run lock taken without waiting, fresh lease id, canonical JobSpec, SCM token at lease), Heartbeat, StreamLogs (4 MiB cap), UploadArtifact (8 MiB), CompleteTask (lease, digest and artifact checks; idempotent per lease and key). AdminService CreateJoinToken/ListRunners/RevokeRunner (org-admin), CLI `runner-token create`, `runners list|revoke` | `8c7fe47` |
| 4 | JobSpec | Built by the reconciler from the frozen snapshot (repo, profiles, templates, data plans, pack artifact types); profiles meet policy at task creation; task id inside the digest, credentials outside (ADR 0012) | `b3a8ac3`, `9c9e772` |
| 5 | `runner/` | Lease loop with capacity, heartbeats that cancel on a lost lease, repo mirror + `--reference` clone with the git dir outside the sandbox mount and hooks disabled, reuse of a pushed commit carrying the task trailer, setup → harness or script → commit (`Bloomery-Task` trailer, outputs file excluded) → non-forced push → artifacts → CompleteTask with retries; `bloomery runner --config` | `d40f178` |
| 6 | Run branch | `bloomery/run-<12 hex>` from `baseCommit` (frozen when the workflow touches the repo); sequential nodes start from the branch tip | `b3a8ac3`, `d40f178` |
| 7 | Action `scm.openMergeRequest` | Runs on the server's action worker (never leased to runners), idempotent per task, recorded in `merge_requests` | `8c7fe47` |
| 8 | Demo assets | `examples/demo-repo` (Python library with unittest, `.bloomery/mock.yaml`), `examples/workflows/demo.yaml` | `2b18a9d` |
| 9 | `bloomery demo` | Embedded PostgreSQL + server + runner, implement → check → review (approved via API) → test (unittest in the sandbox) → open-mr; `bloomery dev` now runs a runner too | `2b18a9d` |

Design decisions recorded while implementing (DESIGN updated in en + vi):
- ADR 0012 (runner protocol and run workspace): JobSpec from the snapshot, profile/policy meeting, run branch, server-side actions, join tokens, lease ids, trailer-based reuse, unary logs/artifacts, `produces` resolution.
- §3, §12.1–12.4, §17.3, §18.1, §23, §27.1 (`scm`, `artifactStore`), §27.2 (runner config, key outside mounts).
- Deferred to `docs/BACKLOG.md`: labels and pools, skills/MCP/AGENTS.md delivery (M4), verify (runner refuses rather than skips), mirror pruning, presigned uploads, process sandbox rlimits.

Bugs the tests found and fixed: the JobSpec read back from `jsonb` no longer matched its digest
(lease now re-canonicalizes with JCS and checks it); `produces: [spec]` (a pack artifact type) was
treated as a file path.

Coverage (unit + integration, conformance included): runnerapi 83.6%, runner 78.5%, action-scm
97.9%, artifact-fs 79.9%, harness-mock 95.3%, sandbox-process 88.6%, scm-local 87.2%, signer-file
86.3%; 80.0% of statements across these packages.

### DoD check

**1. `bloomery demo` finishes in < 60 s, the run is `succeeded`, the run branch has the agent's commit, and a local MR record exists.** ✅
```
$ make build && time ./bin/bloomery demo
▸ embedded PostgreSQL ready (700ms)
▸ sample repository /var/folders/…/bloomery-demo-3171268305/demo-repo.git
▸ server listening on http://127.0.0.1:56273
▸ applied 6 resources from examples/workflows/demo.yaml
▸ runner registered (process sandbox, mock harness)
▸ run b8818866-8f2a-4101-98fc-2b920ca778d2 started by alice on branch bloomery/run-b88188668f2a
    implement running
    implement succeeded
    check     succeeded
    review    waiting_approval
    review    approved by bob (automatically)
    review    succeeded
    test      running
    test      succeeded
    open-mr   running
    open-mr   succeeded
✓ run b8818866-8f2a-4101-98fc-2b920ca778d2 succeeded in 1.9s
  branch bloomery/run-b88188668f2a at 7dc4b93a4cb1aed3d992cec6b45a737c00e2b421
  merge request !1 "Add farewell()": bloomery/run-b88188668f2a → main
./bin/bloomery demo  0.61s user 0.69s system 51% cpu 2.541 total
```
The agent's commit on the run branch (from a `--keep` run):
```
$ git -C …/demo-repo.git log --stat main..bloomery/run-685e54e62942
Author: Bloomery Runner <runner@bloomery.invalid>
    bloomery: implement

    Bloomery-Task: b759069e-14ea-4fcc-a826-7696761d1f45
    Bloomery-Run: 685e54e6-2942-4634-bf36-74c528ddcf7f
    Bloomery-Node: implement
    Bloomery-Outputs: eyJyZWFkeUZvclJldmlldyI6dHJ1ZSwic3VtbWFyeSI6IkFkZGVkIGZhcmV3ZWxsKCkgd2l0aCBhIHVuaXQgdGVzdCJ9
 docs/notes.md          |  5 +++++
 greet/__init__.py      |  5 +++++
 tests/test_farewell.py | 12 ++++++++++++
```
Automated in `cmd/bloomery/demo_integration_test.go` (`TestDemo`: succeeded, < 60 s, one trailer
commit, `farewell` on the branch, MR source SHA = branch tip).

**2. Killing the runner mid-task: the task is re-leased and completes. No duplicate commits.** ✅
```
$ go test -race -tags integration ./cmd/bloomery/ -run 'TestDemo|TestRunnerCrashReleasesTask|TestRunnerEndToEnd|TestRunnerRegistrationOverHTTP' -v
--- PASS: TestDemo (2.56s)
--- PASS: TestRunnerRegistrationOverHTTP (1.04s)
--- PASS: TestRunnerEndToEnd (1.75s)
--- PASS: TestRunnerCrashReleasesTask (9.60s)
ok  	github.com/duongbinh2k1/bloomery/cmd/bloomery	16.434s
```
`TestRunnerCrashReleasesTask`: runner A is stopped while the mock harness sleeps inside the task;
the lease (2 s in the test) expires, the sweeper requeues it, runner B leases it with a new lease id
and the run succeeds with exactly one `Bloomery-Task` commit on the run branch. The other half of
"no duplicates" (a lease that pushed and then died before `CompleteTask`) is covered by
`TestWorkspaceCommitPushAndReuse` (the next lease finds the trailer at the branch tip and reuses the
commit and its outputs) and by `TestExpiredLeaseIsReleasedToAnotherRunner` in `internal/runnerapi`
(the old lease's heartbeat and completion are refused).

Security rule from CLAUDE.md (runner key never inside a sandbox mount), checked by a test:
```
$ go test -race ./runner/ -run 'TestKeyNeverInsideSandboxMounts|TestWorkspaceCommitPushAndReuse' -v
--- PASS: TestKeyNeverInsideSandboxMounts (0.01s)
--- PASS: TestWorkspaceCommitPushAndReuse (0.54s)
```
It covers the key or credential under `workDir`/`cacheDir`, `..` paths and symlinked directories at
config time, and the per-sandbox mount check at creation.

Full suite before the last commit: `make lint` (0 issues), `make test`, `make test-integration`,
`make generate-check` all green.

### Not verified locally
- First-ever `bloomery demo` on a machine without the PostgreSQL binaries downloads them (needs the
  network); the 2.5 s above is with them cached.
- The process sandbox is low assurance (no rlimits, no egress blocking); egress and container
  isolation are M4.
- GitHub Actions workflows still have not run (no remote).

---

## M2 — Core engine

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | Migrations | `0003_runtime.sql`: runs, node_instances, tasks, approvals, signals, run_wakeups, artifacts, attestations, idempotency_keys; `version` columns; `UNIQUE NULLS NOT DISTINCT` activation key (PostgreSQL ≥ 15) | `d3c8a04` |
| 2 | Pure `Reconcile` | gate (then/else, maxVisits), human (count, minApprovers, reject → onReject.goto with feedback, `retro-<node>.md`, maxRejects), wait (signal, match, timeout via WakeAt), agent/script/action (idempotent task + payload with rendered templates and node-layer policy), run start/complete/cancel/fail | `c7e4280` |
| 3 | Applier, worker, timers, sweeper | One transaction per run: claim wakeup (SKIP LOCKED) → try run lock → DB clock → reconcile → apply (state + outbox + audit) → reschedule; LISTEN + 1 s poll; poison runs fail with `engine_error`; sweeper requeues expired leases, `failed(lost)` after MaxLeaseCount | `dd05415` |
| 4 | Snapshot | `resource.RunInputs`: workflow revision + effective policy to the Workflow layer, read in the StartRun transaction; violations reject the run; `baseCommit` empty until M3 | `b3176fc` |
| 5 | RunService, InboxService | StartRun (Idempotency-Key), GetRun, ListRuns, CancelRun, SendSignal (Idempotency-Key), WatchRun; ListInbox, Approve, Reject with job roles (pack role mapping) and separation of duties; CLI `run …`, `inbox …` | `b3176fc` |
| 6 | Authz | Static users + bearer tokens, `bloomery dev` generates `.bloomery/users.yaml`; RBAC from Organization/Unit admins and Project owners/members/viewers/jobRoles; admins cannot run or approve without a project role | `c10281a` |
| 7 | Tests | 44 reconciler table cases + 2 rapid properties; crash at every apply (before and after commit); 4 engines × 200 runs; sweeper; poison run; frozen snapshot; concurrent idempotent StartRun; CLI DoD test | all |
| 8 | ADRs | 0002 (implementation notes), 0010 (wakeup claim and rescheduling), 0011 (static users and RBAC) | |

Design decisions recorded while implementing (DESIGN updated in en + vi):
- §7.3: timers are `run_wakeups` rows; `artifacts.content` for small server-made files; `idempotency_keys`; PostgreSQL ≥ 15.
- §9.2: one transaction per run, every writer takes the run lock first, rescheduling rules, DB clock, poison runs (ADR 0010).
- §11.1, §11.2, §27.1: users file, where role bindings live, default rules, `auth.usersFile` / `auth.disabled` (ADR 0011).
- Deferred: Pause/Resume/RaiseBudget/SubmitForm, input type checks, `blocked(policy)`, error branches, idempotency key TTL (`docs/BACKLOG.md`).

Bugs the tests found and fixed: a node left `running` without a task when a later node failed the
run in the same decision (table test); NUL byte in the idempotency lock key and busy runs logged as
errors (CLI DoD test).

Coverage: engine 83.5%, runs 81.0%, authz 98.4%, authn 92.4%, api 85.4% (with the CLI tests).

### DoD check

Items 1 and 2 were run with the real binary (`make build`, `bloomery dev --dir <tmp>`, then the
CLI) and are automated in `cmd/bloomery/run_cli_integration_test.go` (`TestRunCLI`).

**1. A workflow with only gate/human/wait nodes runs to completion via the CLI.** ✅
```
$ bloomery apply -f examples/getting-started.yaml --as admin      # … release-approval created
$ bloomery run start --project core-gl --workflow release-approval --input version=1.4.0 --as alice
$ bloomery inbox list --as bob
RUN                                   PROJECT  WORKFLOW          NODE    VISIT  ROLE  APPROVALS  WAITING SINCE
9de19e97-7ee3-4332-939e-52f6bc75d3dd  core-gl  release-approval  review  1      SA    0/1        2026-12-10 22:48:53
$ bloomery inbox approve 9de19e97-… review --as alice
error: approve: permission_denied
  - [FORBIDDEN] node_key: alice does not hold job role "SA" required to decide review
$ bloomery inbox approve 9de19e97-… review --comment lgtm --as bob
$ bloomery run signal 9de19e97-… deployed --payload '{"version":"1.4.0"}' --as dave
$ bloomery run get 9de19e97-… --as alice
Run 9de19e97-…  core-gl/release-approval (gen 1)  SUCCEEDED
NODE    VISIT  TYPE   STATUS     DETAIL
triage  1      gate   succeeded
review  1      human  succeeded
deploy  1      wait   succeeded
```

**2. A rejection returns to the correct node with `feedback`; exceeding `maxRejects` fails the run.** ✅
```
$ bloomery inbox reject a3b83878-… review --comment "missing changelog" --as bob
  triage 2 succeeded 'missing changelog'      # onReject.goto target gets the feedback
  review 2 waiting_approval
$ … two more rejections (carol, bob)
Run a3b83878-…  core-gl/release-approval (gen 1)  FAILED
Error: [max_rejects_exceeded] "review" was rejected 3 times; maxRejects is 2 (node review)
```
`bloomery audit verify` afterwards: `audit chain ok: 38 entries`.

**3. Crash and concurrency tests pass with `-count=50`.** ✅ (locally; nightly CI job added)
```
$ make test-stress
go test -race -tags integration -count=50 -run 'TestEngineCrashAtEveryStep|TestEngineConcurrentReplicas|TestStartRunIdempotentUnderConcurrency' ./internal/engine/ ./internal/runs/
ok  	github.com/duongbinh2k1/bloomery/internal/engine	268.236s
ok  	github.com/duongbinh2k1/bloomery/internal/runs	80.543s
go test -race -count=1 -run 'TestReconcileProperties|TestReconcileDecisionInvariants' ./internal/engine/ -rapid.checks=20000
--- PASS: TestReconcileProperties (21.40s)
--- PASS: TestReconcileDecisionInvariants (3.23s)
```
The same target runs in `.github/workflows/nightly.yml`.

### Not verified locally
- The GitHub Actions workflows (`ci.yml`, new `nightly.yml`) have not run yet (no remote).

---

## M1 — Resource store, admission, policy

### Work items

| # | Item | Result | Commit |
|---|---|---|---|
| 1 | `pkg/resource` | Go structs for the 14 kinds, scopes, JSON Schema per kind (invopop → santhosh validator), unknown fields rejected | `eeba89c` |
| 2 | `internal/resource` | Store with generations, revisions, soft delete/revive; admission: schema → semantics → authz (allow-all) → policy → hook | `aaaa26e` |
| 3 | `internal/expr` | Per-context CEL envs, `${{ }}` templates, 4 KiB / 100k cost limits, `now()`/`artifact()` as pure macros | `20fbccc` |
| 4 | Workflow graph validator | §8.4 rules, all problems reported with spec paths | `120bdc2` |
| 5 | `internal/policy` | 19 fields, 6 operators, merge/clamp/explain, 20 golden scenarios | `b2b4ea7` |
| 6 | `ResourceService` + `AdminService` | Apply (dry run), Get, List, Delete, ListRevisions, ExplainPolicy, ExportSchema, AuditVerify; `ErrorDetail` per problem | `f62d41d` |
| 7 | CLI | `apply`, `get`, `delete`, `policy explain`, `schema export`, `audit verify`; `examples/` | `93c98ca` |
| 8 | Audit hash chain | Per-org chain with advisory lock, `audit verify` names the first broken entry | `e8689f2` |
| 9 | ADRs | 0004 (layered policy), 0005 (CEL) | |

Design decisions recorded while implementing (DESIGN updated in en + vi):
- §8.1/§8.3: `has(feedback)` and `artifacts.exists('x')` are not valid CEL; the examples now use `feedback != ""` and `'x' in artifacts` (ADR 0005).
- §8.4: precise cycle rule (every cycle passes a bounded edge), terminal-node and per-type field rules.
- §6.2 / §10: one Policy per scope, layer names, admission rejects only violations raised by the layers the applied resource brings (ADR 0004); unchanged apply is a no-op; soft delete + revive; delete refuses containers with live children; one Organization; global project names.
- §24: `ErrorDetail` gains `message`; one detail per problem.
- Deferred items are in `docs/BACKLOG.md` (policy `rules[]`, `--prune`, Idempotency-Key table, ...).

### DoD check

All four items run with the real binary (`make build`, `bloomery dev`, then the CLI) and are
automated in `cmd/bloomery/resource_cli_integration_test.go` (`TestResourceCLI`).

**1. `bloomery apply -f examples/` creates a sample org, unit, project, policy and workflow.** ✅
```
$ bloomery apply -f examples/
Organization acme created
Unit org/dev-center created
Unit unit/dev-center/team-a created
Project unit/dev-center/team-a/core-gl created
Policy org/org-baseline created
Policy project/core-gl/core-gl created
Policy unit/dev-center/center-baseline created
SandboxTemplate org/java-integration created
DataPlan project/core-gl/core-gl-seed created
AgentProfile unit/dev-center/ba-writer created
AgentProfile unit/dev-center/sa-designer created
AgentProfile unit/dev-center/team-a/dev-java created
Workflow project/core-gl/feature-delivery created
```
Re-applying prints `unchanged` for every resource.

**2. A project policy raising `agent.maxTurns` above the unit is rejected, naming the field and layer.** ✅
```
$ bloomery apply -f examples/negative/project-loosens-max-turns.yaml
error: apply Policy project/core-gl/core-gl: failed_precondition
  - [POLICY_VIOLATION] agent.maxTurns: project/core-gl sets 60, looser than 40 set by unit/dev-center (ceiling)
```
Also `TestProjectPolicyLooseningIsRejected` (service level). Removing the policy check makes it fail.

**3. `bloomery policy explain` prints the correct source of each field.** ✅
```
$ bloomery policy explain --project core-gl --workflow feature-delivery
FIELD                        VALUE                                  SOURCE                     MANDATORY                              MANDATORY SOURCE
agent.allowedHarnesses       ["claude-code","mock"]                 org                        ["claude-code","mock"]                 org
agent.maxTurns               30                                     project/core-gl            40                                     unit/dev-center
approval.separationOfDuties  true                                   project/core-gl            true                                   project/core-gl
budget.runUsdMax             50                                     unit/dev-center            50                                     unit/dev-center
evidence.required            true                                   org                        true                                   org
sandbox.egressAllow          ["gateway","git","registry.internal"]  unit/dev-center            ["gateway","git","registry.internal"]  unit/dev-center
sandbox.minIsolation         "container"                            org                        "container"                            org
task.timeoutMinutes          45                                     workflow/feature-delivery  -                                      -
verify.maxFixRounds          3                                      unit/dev-center            -                                      -
```
Each source matches `examples/getting-started.yaml` (e.g. maxTurns: default 30 from the project,
ceiling 40 from dev-center, which tightened the org's 50). Merge semantics: 20 golden scenarios in
`internal/policy/testdata/merge`.

**4. A workflow with an unbounded cycle is rejected.** ✅
```
$ bloomery apply -f examples/negative/unbounded-cycle.yaml
error: apply Workflow project/core-gl/endless-review: invalid_argument
  - [INVALID] spec.nodes: unbounded cycle check → write → check: add maxVisits to a gate or onReject.maxRejects to a human node in the cycle
```

Audit after the run: `audit chain ok: 13 entries`. Tampering with an entry is detected at that entry
(`TestAppendAndVerify`); concurrent applies keep one valid chain (`TestConcurrentAppliesAreSerialized`).

**Plan conventions:** tests for every new behavior ✅ · policy golden files ✅ · design changes in
DESIGN (en + vi) and ADRs ✅ · no TODOs in code ✅ · every resource write has audit + outbox in the
same transaction ✅

Final run, clean test cache:
```
make lint              PASS
make test              PASS
make test-integration  PASS   (cmd/bloomery, internal/{api,audit,devenv,expr,policy,resource,server,store}, pkg/resource)
make build             PASS
make generate-check    PASS
```
Coverage (with integration tests): policy 88.8%, expr 90.7%, resource 84.2%, pkg/resource 84.5%,
api 84.9% (counting the CLI tests that drive it), audit 77.4% (the gap is DB error branches).

### Not verified locally
- GitHub Actions has still not run (no remote).

---

## M0 — Project skeleton

### Work items

| # | Item | Result |
|---|---|---|
| 1 | `go.mod`, layout per §26 with `doc.go` | Module `github.com/duongbinh2k1/bloomery`. `go 1.26.0` (connect v1.21 requires it; satisfies "Go ≥ 1.25") |
| 2 | Makefile targets | `build`, `test`, `test-integration`, `lint`, `generate`, `generate-check`, `web`, `e2e`, `tools`. `web` and `e2e` print a placeholder until M8/M3 |
| 3 | buf + `HealthService.Check` | `buf.yaml`, `buf.gen.yaml` (go + connect-go local, TS via pinned remote `buf.build/bufbuild/es:v2.17.0`) |
| 4 | `internal/store` + `0001_init.sql` | pgx pool, sqlc (`Ping`), embedded goose migrations with a Postgres session lock; tables `resources`, `resource_revisions`, `audit_log`, `outbox` |
| 5 | `internal/devenv` | Embedded PostgreSQL 16 in `./.bloomery/pg`, random port, generated 0600 password, dir lock, orphan recovery after a crash |
| 6 | `cmd/bloomery` | `dev`, `server`, `migrate up|status`, `version` |
| 7 | CI | `.github/workflows/ci.yml`: lint, generate-check, unit + build, integration |
| 8 | ADRs | 0001, 0002, 0003, 0009 |

Extra, not in the plan:
- `depguard` rules in `.golangci.yml` enforce the import boundaries (pkg/ and plugins/ never import internal/; `internal/engine/reconcile*.go` does no I/O). Verified by adding forbidden imports and seeing all three rules fire.
- Dev tools are pinned one module per tool under `tools/` (their dependency graphs conflict when shared) and installed into `bin/tools`.
- Integration tests use the `integration` build tag.

### DoD check

**1. `bloomery dev` prints a URL; `curl -X POST .../bloomery.v1.HealthService/Check -d '{}'` returns OK.** ✅

```
$ ./bin/bloomery dev --listen 127.0.0.1:18080
Bloomery dev server: http://127.0.0.1:18080 (Ctrl-C to stop)
$ curl -X POST http://127.0.0.1:18080/bloomery.v1.HealthService/Check -H 'Content-Type: application/json' -d '{}'
{"status":"STATUS_SERVING", "version":"6d9b41c-dirty"}
```
Ctrl-C shuts down the HTTP server and the embedded Postgres cleanly. Automated in
`cmd/bloomery/cli_integration_test.go` (`TestDevPrintsURLAndServesHealth`).

**2. `bloomery migrate status` works against an external Postgres (`BLOOMERY_DATABASE_URL`).** ✅

Run with the binary against a Postgres it did not start (one owned by a separate `bloomery dev` process):
```
$ BLOOMERY_DATABASE_URL=postgres://bloomery:***@localhost:<port>/bloomery?sslmode=disable ./bin/bloomery migrate status
VERSION  STATE    APPLIED AT            FILE
0001     applied  2026-12-10T21:32:03Z  0001_init.sql
$ ... ./bin/bloomery migrate up
schema is up to date
$ ./bin/bloomery migrate status        # without the env var
error: database url is required: set BLOOMERY_DATABASE_URL or --database-url
```
Automated in `TestMigrateUpAndStatusWithEnvURL`. `bloomery server` refuses to start on an
outdated schema (`TestServerRefusesOutdatedSchema`).

**Plan conventions:** `make lint test` green ✅ · tests for every new behavior ✅ · docs updated
where implementation differs from design (Go 1.26 noted in ADR 0001) ✅ · no TODOs in code ✅

Final run, clean test cache:
```
make lint              PASS
make test              PASS
make test-integration  PASS   (cmd/bloomery, internal/api, internal/devenv, internal/server, internal/store)
make build             PASS
make generate-check    PASS
```

Crash recovery (found while verifying): `kill -9` of `bloomery dev` used to leave its Postgres
running and the next start failed. Fixed in `8d2548d`; checked with the binary (orphan stopped,
second `dev` starts, nothing left after Ctrl-C) and by `TestStartPostgresStopsOrphanAfterOwnerDied`,
which fails when the fix is disabled.

### Not verified locally
- The GitHub Actions workflow has not run yet (no remote). First push will tell.
