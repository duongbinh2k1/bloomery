<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
  <img alt="Bloomery" src="docs/assets/logo-light.svg" height="64">
</picture>

### Run AI agents through your delivery process, not around it.

Bloomery orchestrates software delivery with AI agents under your organization's control:
agents write code in sandboxes, gates check their work, people approve, CI signals,
merge requests open. Every step runs under layered policy, a spending cap and signed evidence.

[![CI](https://github.com/duongbinh2k1/bloomery/actions/workflows/ci.yml/badge.svg)](https://github.com/duongbinh2k1/bloomery/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/go-1.26%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue)](LICENSE)
[![Status](https://img.shields.io/badge/status-v0.1%20alpha-ff7a1a)](docs/PROGRESS.md)

[Documentation](https://duongbinh2k1.github.io/bloomery/) · [Quickstart](docs/en/guide/quickstart.md) · [How it compares](docs/en/comparison.md) · [Design](docs/en/DESIGN.md) · [Tiếng Việt](docs/vi/guide/quickstart.md)

</div>

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/run-detail-light.png">
  <img alt="A run in the Bloomery UI: the workflow graph with an agent, a gate, a human review, a foreach over stories, tests, and a wait for CI" src="docs/assets/screenshots/run-detail-dark.png">
</picture>

## Why Bloomery

Coding agents are good at writing code. Shipping that code needs more:
somebody decides what gets built, the work is checked, people sign off,
spending stays within limits, and afterwards you can show what happened.
Bloomery is the control plane for that process. It does not replace your
agent, your CI or your Git host. It drives them, one step after another,
under rules your organization sets.

- **Workflows as graphs.** Agent, script, gate, human, wait, foreach and
  action nodes, with bounded loops and parallel stories that are integrated
  in order.
- **Policy that only tightens.** Organization → Unit → Pack → Project →
  Workflow → Node. A lower layer that tries to loosen a mandatory limit is
  rejected when it is applied, and the error names the layers involved.
- **Agents in sandboxes, keys outside.** Runners lease tasks and run the
  agent in a sandbox whose network is blocked by default. They sign an
  in-toto attestation outside the sandbox. The server checks the lease and
  the JobSpec digest before it accepts a result.
- **Self-verification.** The project's own checks run after the agent.
  Failures go back to the agent until a fix budget runs out. Protected
  paths, such as tests, cannot be edited.
- **Budgets.** Each task gets one capped model key through the gateway.
  When a run reaches its ceiling it blocks until an owner raises the limit.
- **Skills and MCP servers under review.** Agent Skills are pinned by
  digest, ranked by risk, and usable only once someone other than the
  author approves them. Remote MCP servers sit behind a gateway on the
  runner: credentials stay outside the sandbox, only reviewed tools can be
  called, and a tool that changes after review fails the task.
- **Proof.** An append-only audit log with hash chaining and signed
  checkpoints, plus process metrics: lead time, first-pass rate, autonomy
  and rework.
- **Plugins for everything external.** Sandbox, agent harness, SCM, model
  gateway, signer, artifacts, events, chat, issue trackers and secret
  stores are all plugins. They run in-process or ship as signed OCI
  artifacts. Builtin: GitHub, GitLab and Bitbucket Cloud; approvals in
  Slack and Microsoft Teams; Jira tickets that follow the run; secrets
  from Vault, AWS Secrets Manager, GCP Secret Manager or mounted files.

## Quickstart

```bash
curl -fsSL https://raw.githubusercontent.com/duongbinh2k1/bloomery/main/install.sh | sh
bloomery demo          # the whole reference flow in a temp dir, in seconds
bloomery dev --demo    # server, runner and a demo project at http://127.0.0.1:8080
```

The script installs a release binary for Linux or macOS after checking its
checksum. To build from source instead (Go 1.26+):
`git clone https://github.com/duongbinh2k1/bloomery.git && cd bloomery && make build`.

You need git and Python 3 (for the demo project's tests). You do
not need a container runtime or a model API key: the demo uses the
deterministic `mock` harness and a local Git repository. Sign in to the UI
with a token from `.bloomery/users.yaml`, then continue with the
[Quickstart guide](docs/en/guide/quickstart.md).

To see a real model do the work, [examples/real-run](examples/real-run)
has a business analyst, an architect and a developer agent build a small
web app with Claude Code on DeepSeek in podman sandboxes, with reviews
between the steps.

## A workflow

Workflows, policies, projects and agents are versioned resources, in the
style of Kubernetes. You write them as YAML and load them with
`bloomery apply -f`. This is the reference flow from the demo, shortened:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: demo, scope: project/greet}
spec:
  start: design
  nodes:
    design:   {type: agent, agent: mock-coder, prompt: "Split the feature into stories.", next: check}
    check:    {type: gate, when: "nodes['design'].outputs.readyForReview == true", then: review, else: design}
    review:   {type: human, approvers: {role: Reviewer, count: 1}, next: stories}
    stories:
      type: foreach
      items: "nodes['design'].outputs.stories"
      maxParallel: 2
      template: {type: agent, agent: mock-coder, prompt: "Story ${{ item.id }}: ${{ item.title }}", verify: true}
      integrate: {strategy: sequential, onConflict: fail}
      next: test
    test:     {type: script, run: python3 -m unittest discover -s tests -v, next: ci}
    ci:       {type: wait, signal: ci.pipeline.succeeded, next: open-mr}
    open-mr:  {type: action, action: scm.openMergeRequest}
```

```bash
bloomery apply -f examples/ --as admin
bloomery run start --project greet --workflow demo --watch
bloomery policy explain --project greet --workflow demo   # which layer set each limit
```

The complete file is [examples/workflows/demo.yaml](examples/workflows/demo.yaml).
The [workflow guide](docs/en/guide/workflows.md) covers every node type.

## How it works

```mermaid
flowchart LR
  subgraph CP["Control plane · bloomery server"]
    direction TB
    API["API + admission<br/>(schema, CEL, authz, policy)"]
    ENG["Engine<br/>(pure reconciler)"]
    PG[("PostgreSQL<br/>state, outbox, audit")]
    API --> PG
    ENG <--> PG
  end
  subgraph RN["Runner · your hosts"]
    R["bloomery runner<br/>signing key, short-lived credentials"]
    SB["Sandbox<br/>agent harness, build, tests<br/>egress blocked by default"]
    R --> SB
  end
  UI["Web UI · CLI"] --> API
  R -- "outbound only: lease, logs, results" --> API
  CP -- "plugins" --> EXT["SCM · model gateway · events · artifacts"]
```

The system has three trust zones:

- **The server** holds all state in PostgreSQL. Its engine is a pure
  function from a run's frozen snapshot to the next decision, which keeps
  it crash-safe and testable.
- **Runners** only connect *out* to the server. They hold the signing key
  and never run agent code themselves.
- **Sandboxes** are untrusted. Each one gets only the network allowlist in
  its JobSpec.

A run freezes everything it depends on when it starts: the workflow, the
effective policy, and the digest of every skill and MCP server its agents
use. Changing configuration later does not change a running run, and each
task's signed attestation lists what it used. See
[Skills and MCP servers](docs/en/guide/skills.md).

Read [DESIGN.md](docs/en/DESIGN.md) for the full picture and
[docs/adr](docs/adr/) for the decisions behind it.

## The UI

A single binary serves a web UI for the day-to-day work: start runs, follow
the graph live, decide approvals, raise budgets, review and approve skills,
and inspect evidence, runners and resources. It has light and dark themes.

<table>
  <tr>
    <td width="50%"><img alt="Start a run: pick a workflow and see what will happen" src="docs/assets/screenshots/start-run-dark.png"></td>
    <td width="50%"><img alt="Inbox: decisions waiting on you" src="docs/assets/screenshots/inbox-dark.png"></td>
  </tr>
  <tr>
    <td align="center"><sub>Start a run: the plan, the inputs and the equivalent CLI</sub></td>
    <td align="center"><sub>Inbox: approvals, forms, budget raises, skill and MCP server reviews waiting on you</sub></td>
  </tr>
  <tr>
    <td colspan="2"><picture>
      <source media="(prefers-color-scheme: light)" srcset="docs/assets/screenshots/skills-light.png">
      <img alt="Skills: every skill with its risk tier, review state, pinned bundle and owners" src="docs/assets/screenshots/skills-dark.png">
    </picture></td>
  </tr>
  <tr>
    <td colspan="2" align="center"><sub>Skills: risk tier worked out by the server, review by another owner, bundles pinned by digest</sub></td>
  </tr>
</table>

## Deploy

- **Single binary:** `bloomery server` with an external PostgreSQL, and
  `bloomery runner` on hosts close to your code. Release builds are
  available for linux and darwin on amd64 and arm64. On a version tag, CI
  signs them with cosign.
- **Docker Compose:** [deploy/compose](deploy/compose) starts PostgreSQL,
  the server, a runner, LiteLLM and MinIO.
- **Operations:** the [operations guide](docs/en/guide/operations.md)
  covers installation profiles, a production checklist, backups, key
  rotation, revoking runners and monitoring.

## Documentation

| | English | Tiếng Việt |
|---|---|---|
| Quickstart | [quickstart.md](docs/en/guide/quickstart.md) | [quickstart.md](docs/vi/guide/quickstart.md) |
| Writing workflows | [workflows.md](docs/en/guide/workflows.md) | [workflows.md](docs/vi/guide/workflows.md) |
| Policies | [policies.md](docs/en/guide/policies.md) | [policies.md](docs/vi/guide/policies.md) |
| Packs | [packs.md](docs/en/guide/packs.md) | [packs.md](docs/vi/guide/packs.md) |
| Skills and MCP servers | [skills.md](docs/en/guide/skills.md) | [skills.md](docs/vi/guide/skills.md) |
| Plugins | [plugins.md](docs/en/guide/plugins.md) | [plugins.md](docs/vi/guide/plugins.md) |
| Operations | [operations.md](docs/en/guide/operations.md) | [operations.md](docs/vi/guide/operations.md) |
| Design | [DESIGN.md](docs/en/DESIGN.md) | [DESIGN.md](docs/vi/DESIGN.md) |

Also see: [architecture decisions](docs/adr/), [security review](docs/security-review.md),
[performance](docs/perf.md), [changelog](CHANGELOG.md), [roadmap](docs/ROADMAP.md), [backlog](docs/BACKLOG.md).

## Status

v0.1 is feature-complete: milestones M0–M9 are done, and the self-checks for
each one are recorded in [docs/PROGRESS.md](docs/PROGRESS.md). What has
shipped since (registries, more providers, holdout checks, runs from
issues and schedules, among others) is in the [changelog](CHANGELOG.md). APIs are
`v1alpha1` and may still change between minor versions. Planned work is
listed in [docs/BACKLOG.md](docs/BACKLOG.md).

## Contributing

Issues, questions and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md)
covers setup, the checks to run and how design changes are recorded;
[CLAUDE.md](CLAUDE.md) describes the layout, the dependency boundaries and
every make target. Everyone follows the [code of conduct](CODE_OF_CONDUCT.md).

## Security

Please report vulnerabilities privately through
[GitHub security advisories](https://github.com/duongbinh2k1/bloomery/security/advisories/new),
not in a public issue; see [SECURITY.md](SECURITY.md). The threat model and its checks are in the
[security review](docs/security-review.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
