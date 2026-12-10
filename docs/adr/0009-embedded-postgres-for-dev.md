# 0009 — Embedded Postgres for dev instead of SQLite

- Status: Accepted
- Date: 2026-12-10

## Context
`bloomery dev` must run everything on a laptop with one command (DESIGN G3),
and tests must exercise the real engine (SKIP LOCKED, advisory locks,
LISTEN/NOTIFY, jsonb). SQLite would be zero-setup but has none of those.

## Decision
Use `fergusstrange/embedded-postgres` to run a real PostgreSQL 16 (the
minimum supported version) for `bloomery dev` and integration tests.
Data lives in `./.bloomery/pg` with a generated 0600 password. Binaries are
downloaded once and extracted once per version into the user cache dir,
under a file lock because `go test` runs packages in parallel processes.

## Consequences
- One SQL dialect everywhere; dev and tests behave like production.
- First run downloads ~30 MB and extracts ~140 MB of binaries (tens of seconds); later
  starts take about a second.
- Integration tests are gated by the `integration` build tag so `make test`
  stays fast and offline.

## Alternatives considered
- SQLite for dev: different dialect, no SKIP LOCKED/advisory locks/NOTIFY.
- Docker Postgres: requires Docker on every developer machine and in tests.
