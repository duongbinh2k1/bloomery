# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project

Bloomery is an open-source framework that orchestrates AI-assisted software delivery under the organization's control.

- Design: `docs/en/DESIGN.md` (the source of truth for the architecture).
- Plan: `docs/en/IMPLEMENTATION_PLAN.md` (milestones, in order, M0 → M9).
- Architecture decisions: `docs/adr/` (template: `0000-template.md`; planned ADRs listed in DESIGN §31).

**Language:** English is the canonical language. Code, comments, commit messages, this file, the README, ADRs, `docs/PROGRESS.md`, `docs/BACKLOG.md` and `CHANGELOG.md` are English only. Vietnamese appears only in `docs/vi/` (a translation of `docs/en/` with the same structure) and the Vietnamese labels of the site in `site/.vitepress/config.mts`. A change to DESIGN or IMPLEMENTATION_PLAN updates **both versions in the same commit**; if they disagree, the English one wins. The guides, `index.md` and `comparison.md` also exist in en and vi; a new guide page is added to the sidebar in `site/.vitepress/config.mts`.

**Current status:** see `docs/PROGRESS.md` (M0–M9 done: v0.1 is feature complete; next work is picked from the BACKLOG). Deferred work is recorded in `docs/BACKLOG.md`.

## How to work

1. Before each session, read the relevant section of `docs/en/DESIGN.md` and the current milestone in `docs/en/IMPLEMENTATION_PLAN.md`. Milestone status lives in `docs/PROGRESS.md`.
2. Do **one milestone at a time**. Split it into small steps; each ends with a green build and tests and gets its own commit.
3. At the end of a milestone, check every DoD item and record the result (commands run and a summary of their output) in `docs/PROGRESS.md`.
4. When the design is ambiguous or wrong: choose the simplest option that fits the principles in DESIGN §3, write a short ADR in `docs/adr/`, and update DESIGN if behaviour changes. **Never** silently diverge from the design.
5. A change to an interface in `pkg/` updates DESIGN §23 and the conformance tests in the same commit.
6. A TODO in code needs an issue or a note in `docs/BACKLOG.md`.

## Commands

```
make generate          # buf + sqlc (run after editing proto or SQL); needs the network for the remote TS plugin
make site              # documentation site (VitePress, site/) from docs/ in place; fails on broken links (ADR 0034)
make web               # build the UI (web/, needs Node 22+ and pnpm) into internal/webui/dist for `make build` to embed; without it the binary serves a "no UI built" page
make build             # build ./bin/bloomery
make test              # unit tests (-race), no network
make test-integration  # adds build tag `integration`: embedded Postgres
make test-stress       # engine crash + concurrency tests with -count=50 (nightly CI), ~10 min
make test-chaos        # random server SIGKILLs during e2e; results must match a run without kills (BLOOMERY_CHAOS_SEED to reproduce)
make perf              # 200 concurrent runs on one Postgres, prints a latency table (docs/perf.md); PERF_RUNS=N to change the load
make release           # tar.gz for linux/darwin × amd64/arm64 + SHA256SUMS into ./dist (a v*.*.* tag makes CI sign with cosign and push images)
make lint              # golangci-lint + buf lint
make generate-check    # fails if generated code is stale (used by CI)
./bin/bloomery dev     # local run: embedded Postgres in ./.bloomery/pg, server on 127.0.0.1:8080, plus a runner (registers once an Organization exists)
./bin/bloomery dev --demo   # as above, with a demo project loaded to walk through §29 in the UI (http://127.0.0.1:8080, sign in with a token from .bloomery/users.yaml)
./bin/bloomery users init --file users.yaml   # create a users file with random tokens (admin is org-admin)
./bin/bloomery whoami --as alice   # the user, sign-in method and IdP groups the server sees; `group:<name>` in admins/owners/members/jobRoles grants roles by group (ADR 0043)
./bin/bloomery dev seed --server URL --users-file F --repo-dir D   # load the demo project into a running server (used by compose)
./bin/bloomery plugin push oci://REG/REPO:TAG --manifest plugin.yaml --binary linux/amd64=PATH   # package an external plugin (ADR 0024)
./bin/bloomery skill push ./skills/api-standard --scope org --version 1.0.0 --as admin   # package a directory with SKILL.md, upload it and apply a Skill pinned by digest (ADR 0025)
./bin/bloomery skill approve api-standard --scope org --as alice   # an owner other than the pusher approves the current bundle; `skill list` shows status and risk tier
./bin/bloomery check-rules push ./rules/go-service --as admin   # package rule files (lint, architecture) and print the digest to pin in `Pack.spec.checkRules`; runs mount them read-only at `$BLOOMERY_CHECK_RULES/<pack>` (ADR 0050, needs a container sandbox)
./bin/bloomery holdout push ./qa/holdout --as admin   # QA's hidden test bundle; pin in `Pack.spec.holdout: {digest, run}`; runs on the agent task's commit in a fresh sandbox after the agent finishes, keeping only passed/failed (ADR 0058, needs a container sandbox)
./bin/bloomery skill show api-standard --scope org --file SKILL.md   # list a bundle's files or print one to read before approving
./bin/bloomery mcp pin https://mcp.example.com/mcp --header-env Authorization=JIRA_AUTH   # print toolPins for an McpServer; the runner only allows pinned tools through the MCP gateway
./bin/bloomery mcp pin --image ghcr.io/acme/mcp@sha256:<hex> --env-from GITHUB_TOKEN=GH_TOKEN -- stdio   # the same for a stdio server run from a digest-pinned image (ADR 0076); the runner starts it as a sidecar container next to the sandbox (docker sandbox only), credentials from runner.yaml mcpServers.<name>.envFromSecrets
./bin/bloomery lesson list --state pending --as alice   # lessons agents proposed (nodes with `lessons`, ADR 0026); `lesson approve|reject <id>` to approve or withdraw; a KnowledgeSource `{connector: lessons}` at that scope serves approved lessons
./bin/bloomery mcp approve jira --scope org --as alice   # an owner other than the author approves an McpServer's current spec (ADR 0027); runs refuse unapproved McpServers; `mcp list` shows status
./bin/bloomery schedule list --project core-gl --as alice   # schedules in Project.spec.schedules (ADR 0036): owner, next slot, last result
./bin/bloomery report inventory --since 2026-01-01 -o csv --as admin   # AI inventory from signed attestations (ADR 0049): harness, model with provider, Skills and MCP servers by digest with approvers
./bin/bloomery identity link github --login octocat --as alice   # one-time code; comment `/bloomery link <code>` as that login on an issue to link (ADR 0029), then label it or comment `/bloomery run <wf>` to start a workflow with `triggers.issue`
./bin/bloomery identity link slack --login U0123ABCD --as bob   # link a Slack member id (send `/bloomery link <code>` in Slack) to approve with buttons in the `Project.spec.chat` channel (ADR 0037)
./bin/bloomery identity link teams --login <entra-object-id> --as bob   # link Microsoft Teams (send the bot `link <code>`), approve with Adaptive Cards (ADR 0062)
cd deploy/compose && cp .env.example .env && docker compose up -d --build   # compose profile: Postgres, server, runner, LiteLLM, MinIO
./bin/bloomery demo    # runs the full §29 sample workflow (agent → gate → review → foreach over 2 stories → integrate → test → wait for CI signal → MR) in a temp dir, ~4s
./bin/bloomery demo --node-budget 0.01   # adds the budget scenario: blocked(budget) → budget.exceeded webhook → the owner raises the ceiling
./bin/bloomery run resume <run-id> --as admin   # a run the engine cannot process is held instead of failed (ADR 0067); an org-admin resumes it after an upgrade or a data fix
./bin/bloomery runner --config runner.yaml                             # standalone runner; the first start needs a join token (bloomery runner-token create)
./bin/bloomery apply -f examples/ --as admin                           # load sample data; --as reads the token from .bloomery/users.yaml (generated by bloomery dev)
./bin/bloomery policy explain --project core-gl --workflow feature-delivery --as admin
go test ./internal/policy -run TestMergeGolden -update                 # rewrite the policy golden files
```

Run a single test:

```
go test -race ./internal/server -run 'TestResolveConfig/unknown_key' -v
go test -race -tags integration ./internal/store -run TestMigrateUpConcurrentReplicas -v
```

Build tags: `integration` (embedded Postgres), `docker` (needs Docker), `realagent` (needs a real agent). Only unit tests run by default.

Dev tools (buf, sqlc, protoc-gen-*, golangci-lint v2) are pinned **one module per tool** in `tools/<name>/go.mod` (a shared module makes their dependencies conflict), and `make` installs them into `bin/tools/`. Nothing but Go needs to be installed.

Embedded Postgres (`internal/devenv`, ADR 0009) is a native binary, **not a container**: downloaded once to `~/.embedded-postgres-go/`, extracted to `<user cache>/bloomery/postgres/<version>/`, and run as a normal process on localhost. Tests use `pgtest.Start(t)` for their own instance in a temp dir. Generated code (`gen/`, `internal/store/db/`) is committed and never edited by hand.

`bloomery migrate status` and `bloomery server` use an external Postgres via `BLOOMERY_DATABASE_URL` or `--database-url`. `server` refuses to start on an unmigrated schema. Behind PgBouncer in transaction mode: `database.directUrl` (a direct connection) for the engine's LISTEN, and run `migrate up` over a direct connection.

## Architecture overview

One Go binary, `bloomery`, holds the server, the runner, the CLI and `dev`. Three planes with different trust levels (DESIGN §4):

- **Control plane** (`bloomery server`, `internal/`): resource store + admission, engine, policy, authz, budget, evidence, audit, outbox. All state is in Postgres.
- **Runner daemon** (`runner/`): only connects **out** to the server (long-poll `LeaseTask`), holds the Ed25519 signing key and short-lived credentials, never runs agent code.
- **Sandbox** (`SandboxProvider` plugin): untrusted; runs the agent harness, builds and tests. No keys; egress blocked except for an allowlist.

Things that take several files to understand:

- **The engine is a reconciler, not a durable function** (§9). `Reconcile(snap, state, now) → Decision` is pure; the `Applier` applies a `Decision` in one transaction (state + tasks + outbox + audit). It is triggered through the `run_wakeups` table (`FOR UPDATE SKIP LOCKED` + a per-run advisory lock + `LISTEN/NOTIFY bloomery_wakeup` + a 1s poll). A timer is just a wakeup with a future `due_at`. A wakeup is only deleted in the same transaction as the Apply.
- **Kubernetes-style resource model** (§6): all configuration (Workflow, Policy, Pack, Project…) is a resource in the `resources` table; a `spec` change bumps `generation` and writes an immutable `resource_revisions` row. `bloomery apply -f` goes through the admission pipeline (schema → semantics/CEL → authz → policy → plugin hooks).
- **Immutable snapshot**: when a run is created, the workflow, effective policy, packs and skills are frozen; later configuration changes do not affect running runs.
- **Layered policy** (§10): Organization → Unit → Pack → Project → Workflow → Node. Every field has a merge operator (`ceiling`, `floor`, `subset`, `superset`, `stickyTrue`, `ordered`). `mandatory` can only tighten (a violation is refused at admission, never silently clamped); `defaults` are clamped by `mandatory`. Computed at run creation and at task creation (adding the Node layer), stored in the snapshot and the JobSpec.
- **JobSpec + evidence** (§12, §19): `jobspec_digest = sha256(JCS(JobSpec without credentials))` goes into the DSSE/in-toto attestation the runner signs outside the sandbox. The server checks the lease and the digest again on `CompleteTask`.
- **The core owns semantics, plugins own integrations** (§23): everything that touches an external system (sandbox, harness, SCM, gateway, signer, artifacts, events…) is a plugin under `plugins/`, with its interface in `pkg/plugin/...` and conformance tests in `conformance/`.

## Code conventions

- Go ≥ 1.25. Format with `gofmt`. Lint with `golangci-lint` using the repo's config.
- Dependency boundaries:
  - `pkg/` does not import `internal/`
  - `plugins/` imports only `pkg/`
  - `internal/engine/reconcile*.go` does no I/O (no DB, no wall clock: `now` is a parameter)
- `gen/` is generated from proto; never edit it by hand.
- Errors: wrap with `fmt.Errorf("...: %w", err)`. API errors use a Connect code + `ErrorDetail`.
- Every I/O function takes `context.Context` as its first parameter.
- No stateful global variables, except the builtin plugin registry.
- Log with `log/slog`, always with `run_id`/`node_key`/`task_id` when known.
- SQL lives in `internal/store/queries/*.sql`, generated with sqlc. Never build SQL from strings.
- Migrations (goose, embedded) are forward-only, numbered in order; never edit a merged migration.
- Every state change writes its outbox event and audit record in the **same transaction**.
- Every state-changing RPC is idempotent (`Idempotency-Key`).
- Proto: only add fields; never renumber.

## Testing

- New behaviour needs tests. Reconciler tests are table-driven (plus property tests with `pgregory.net/rapid`). Policy uses golden files in `testdata/`.
- Tests that need Docker carry the `docker` build tag; tests that need a real agent carry `realagent`. Neither runs by default.
- Default tests never use the external network: use the `mock` harness, the `local` SCM and fake HTTP servers.
- Engine concurrency and crash tests are never disabled or skipped.

## Security (mandatory)

- Never commit secrets, keys or tokens. Dev keys are generated at runtime into `./.bloomery/` (gitignored).
- The runner's signing key is never under a path mounted into the sandbox. A test must check this.
- The sandbox blocks egress by default and opens only the allowlist from the JobSpec.
- Never log credentials, full prompts or file contents at info level; only at debug, behind a flag.

## Commits

- Conventional Commits: `feat(engine): ...`, `fix(policy): ...`, `test: ...`, `docs: ...`.
- One idea per commit. Reference the milestone when it makes sense: `feat(runner): lease long-poll (M3)`.
