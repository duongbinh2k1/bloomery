# 0018 — Seed data provider

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §14 `seed`: "runs a DB container on the sandbox network, loads
fixtures; dies with the sandbox". Until M4 docker sandboxes ran with
`--network none` and had no way to start a second container, and the
DataProvider interface was a placeholder.

## Decision
- `pkg/plugin/data.Provider{Info, Provision(ctx, Plan, sb), Release(ctx, sb,
  Handle)}`; `Release` takes the sandbox because the data lives next to it.
  Builtins `none` and `seed` (plugin `data-seed`) are keyed by mode; the
  runner picks the provider from the JobSpec's `dataPlan.mode`.
- Optional `sandbox.Attacher{Attach(ctx, Service), Detach(ctx, name)}`. The
  docker provider now gives every sandbox its own `--internal` network
  `bloomery-sb-<id>` (no default route; previously `none`), so the egress
  sidecar (ADR 0016) and services share one shape. A service runs on that
  network only, aliased by name, with no-new-privileges, 512 pids, 1 GiB; it
  is not read-only and keeps image capabilities because database entrypoints
  change users. Files are bind-mounted read-only. Readiness reads
  `/proc/net/tcp{,6}` inside the service for a listening socket, so the image
  needs no client tools; database images open TCP only after init scripts.
  Destroy removes services, sidecar and network.
- `seed` reads fixtures from the workspace and mounts them as
  `/docker-entrypoint-initdb.d/NN-<base name>` (the convention of postgres,
  mysql, mariadb and mongo images). It guesses port and a password for
  well-known images; `seed.port` and `seed.env` (new optional fields of
  `SeedData`) override. Commands get `BLOOMERY_DATA_HOST=db`,
  `BLOOMERY_DATA_PORT`, the seed env and libpq `PG*` for postgres.
- The default password is a constant: the database is reachable only from
  its sandbox and holds fixtures, never production data.

## Consequences
- Docker test seeds `postgres:18-alpine` and queries it with psql from inside
  the sandbox; unit tests cover env, ordering and errors.
- The process sandbox cannot use `seed` (task fails with `data_failed`).
- Fixture formats beyond what the image's init directory understands (custom
  dumps needing `pg_restore`) need a script fixture.

## Alternatives considered
- Running the database inside the sandbox container: needs the DB binaries in
  every template and mixes agent and data processes.
- A shared database per runner: tasks would see each other's data.
