# Contributing to Bloomery

Thanks for helping. Issues (questions included) and pull requests are welcome.

## Before you start

- **Bugs:** open an issue with the bug template. `bloomery version` and the
  smallest set of commands or resources that shows the problem help most.
- **Features:** open an issue first for anything larger than a small fix,
  so we can agree on the shape before you write code. Planned work is in
  [docs/BACKLOG.md](docs/BACKLOG.md); items there are fair game.
- **Security issues:** do not open a public issue; see [SECURITY.md](SECURITY.md).

## Set up

You need Go 1.26+ and git. Node 22+ and pnpm only for the web UI in `web/`.
The make targets install every other tool into `bin/tools/`.

```bash
git clone https://github.com/duongbinh2k1/bloomery.git && cd bloomery
make build && ./bin/bloomery demo
```

[CLAUDE.md](CLAUDE.md) lists every make target, the package layout and the
dependency boundaries (for example, `pkg/` never imports `internal/`, and
the engine's reconcile code does no I/O).

## Making a change

1. Write a test that fails without your change. New behavior always comes
   with tests; integration tests use the `integration` build tag and an
   embedded PostgreSQL, so they need no Docker.
2. Run the checks:

   ```bash
   make test               # unit tests with -race, no network
   make test-integration   # adds an embedded PostgreSQL
   make lint
   make generate           # after editing proto/ or internal/store/queries/
   make web                # after editing web/
   ```

3. Keep commits small and use [Conventional Commits](https://www.conventionalcommits.org/):
   `feat(engine): …`, `fix(policy): …`, `docs: …`.

## Design changes

- A change in behavior or architecture comes with a short ADR in
  [docs/adr](docs/adr/) (copy `0000-template.md`).
- `docs/en/DESIGN.md` is the source of truth. DESIGN and
  IMPLEMENTATION_PLAN also exist in Vietnamese (`docs/vi/`); change both in
  the same pull request. If you cannot write Vietnamese, say so in the pull
  request and a maintainer will translate.
- A change to an interface in `pkg/` updates DESIGN §23 and the conformance
  tests in `conformance/`.
- Migrations only move forward; never edit a merged migration.

## Writing a plugin

Sandboxes, agent harnesses, SCMs, model gateways, signers, artifact stores
and event sinks are plugins (DESIGN §23). A builtin plugin lives in
`plugins/` and imports only `pkg/`; an external one ships as a signed OCI
artifact (ADR 0024). Every plugin passes the conformance suite for its kind.

## Code of conduct

Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).
