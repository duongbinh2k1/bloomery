# Progress

Milestone status for `docs/en/IMPLEMENTATION_PLAN.md`. English only.

| Milestone | Status |
|---|---|
| M0 — Project skeleton | ✅ Done (2026-12-10) |
| M1 — Resource store, admission, policy | Not started |
| M2 — Core engine | Not started |
| M3 — Runner, process sandbox, mock harness, local SCM | Not started |
| M4 — Verification loop, Claude Code harness, Docker sandbox, egress | Not started |
| M5 — Evidence and verification | Not started |
| M6 — Budget, model gateway, events and webhooks | Not started |
| M7 — Foreach, branch integration, wait/CI, GitLab | Not started |
| M8 — UI and OIDC | Not started |
| M9 — v0.1 finishing | Not started |

---

## M0 — Project skeleton

### Work items

| # | Item | Result |
|---|---|---|
| 1 | `go.mod`, layout per §26 with `doc.go` | Module `github.com/duongbinh/bloomery`. `go 1.26.0` (connect v1.21 requires it; satisfies "Go ≥ 1.25") |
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
