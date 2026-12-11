# Bloomery

Bloomery orchestrates software delivery with AI agents, under your
organization's control. You describe the process as a workflow — agents
write code in sandboxes, gates check their work, people approve, CI
signals, merge requests open — and Bloomery runs it, enforces layered
policy, caps spend, and signs evidence of what happened.

- **Workflows as graphs**: agent, script, gate, human, wait, foreach and
  action nodes; bounded loops; parallel stories integrated in order.
- **Policy that only tightens**: Organization → Unit → Pack → Project →
  Workflow → Node. A layer that loosens a mandatory limit is rejected when
  applied, with the layers named.
- **Agents in sandboxes, keys outside**: runners lease tasks, run the agent
  in a sandbox with egress blocked by default, and sign an in-toto
  attestation outside it. The server checks lease and JobSpec digest.
- **Self-verification**: the project's checks run after the agent; failures
  go back to it, within a fix budget. Protected paths cannot be edited.
- **Budgets**: one capped model key per task through the gateway; runs
  block at their ceiling until an owner raises it.
- **Audit**: hash-chained, append-only log with signed checkpoints.
- **Plugins** for everything external (sandbox, harness, SCM, gateway,
  signer, artifacts, events), in-process or as signed OCI artifacts.

Status: v0.1 milestones M0–M9 are done (see [docs/PROGRESS.md](docs/PROGRESS.md)).
APIs are `v1alpha1` and may still change.

## Try it

```bash
git clone https://github.com/duongbinh2k1/bloomery.git && cd bloomery
make build
./bin/bloomery demo          # the whole reference flow in a temp dir, ~5 s
./bin/bloomery dev --demo    # server, runner and the demo project at http://127.0.0.1:8080
```

Needs Go 1.26+, git and Python 3 (for the demo project's tests). No
container runtime or model key. Continue with the
[Quickstart](docs/en/guide/quickstart.md).

## Documentation

| | English | Tiếng Việt |
|---|---|---|
| Quickstart | [docs/en/guide/quickstart.md](docs/en/guide/quickstart.md) | [docs/vi/guide/quickstart.md](docs/vi/guide/quickstart.md) |
| Writing workflows | [workflows.md](docs/en/guide/workflows.md) | [workflows.md](docs/vi/guide/workflows.md) |
| Policies | [policies.md](docs/en/guide/policies.md) | [policies.md](docs/vi/guide/policies.md) |
| Packs | [packs.md](docs/en/guide/packs.md) | [packs.md](docs/vi/guide/packs.md) |
| Plugins | [plugins.md](docs/en/guide/plugins.md) | [plugins.md](docs/vi/guide/plugins.md) |
| Operations | [operations.md](docs/en/guide/operations.md) | [operations.md](docs/vi/guide/operations.md) |
| Design | [DESIGN.md](docs/en/DESIGN.md) | [DESIGN.md](docs/vi/DESIGN.md) |

Also: [architecture decisions](docs/adr/), [security review](docs/security-review.md),
[performance](docs/perf.md), [backlog](docs/BACKLOG.md).

## Development

```bash
make test               # unit tests (-race), no network
make test-integration   # with an embedded PostgreSQL
make lint
make generate           # after editing proto or SQL
```

See [CLAUDE.md](CLAUDE.md) for layout, conventions and every make target.

## License

Apache License 2.0 — see [LICENSE](LICENSE).
