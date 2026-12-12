# 0042 — Runner pools and placement

- Status: Accepted
- Date: 2026-12-12

## Context

DESIGN §12.2 leases a task to a runner of the task's pool, and a join
token names the pool its runner joins. Every task, though, is queued in
pool `default`: nothing sets `tasks.pool`, so a runner joined to another
pool never gets work. The `RunnerPool` kind exists but nothing reads it,
runner labels are stored but never matched, and no policy says where a
task may run. An organization cannot keep a project's code on runners in
its own network zone or region, or send a task to runners with a GPU.

CI systems separate two things:

- **Groups as a security boundary.** GitHub's runner groups and
  Buildkite's clusters are created by administrators and say which
  repositories may use their runners. A runner joins a group with a token
  an administrator issued.
- **Labels to pick capabilities.** GitHub labels and GitLab tags select a
  runner with the right machine. A self-hosted runner declares its own
  labels, so they are not an access control.

## Decision

### Pools are the boundary, labels pick capabilities

- A **pool** is chosen by an org-admin when making the join token
  (`runner-token create --pool`). Runners cannot choose or change it.
  `default` always exists. Any other pool must be a `RunnerPool`
  resource, at org or unit scope, with a name unique in the organization.
- A `RunnerPool` says which projects may use it: those under its scope,
  narrowed to `allowedProjects` when set. A `RunnerPool` named `default`
  narrows the default pool the same way; without one, every project may
  use it.
- **Labels** stay what the runner declares in its config (`gpu`,
  `arm64`). They choose among runners of a pool. They are never a
  security boundary, and the docs say so. `RunnerPoolSpec.labels`, which
  nothing ever read, is removed.

### Where a task runs

```yaml
kind: Project
spec:
  runsOn: {pool: eu-private, labels: [linux]}
---
kind: Workflow
spec:
  nodes:
    train:
      type: agent
      runsOn: {labels: [gpu]}     # pool from the project
```

- A task of a node runs in the node's `runsOn.pool`, else the project's,
  else `default`. Its required labels are the union of the project's, the
  node's and policy `runner.requiredLabels`. An integrate task uses its
  foreach node's `runsOn`. Action tasks stay on the server.
- Policy `runner.allowedPools` (subset) limits the pools; policy
  `runner.requiredLabels` (superset) adds labels. Both are fields like
  any other, so an organization can keep a unit's tasks in its pools.
- **At run start**, the server checks that every pool the project and
  its workflow name exists and lets the project use it, and refuses the
  run otherwise. The project's `runsOn` is frozen in the snapshot.
- **At task creation**, the engine resolves the pool and labels with the
  task's effective policy (Node layer included). A pool outside
  `runner.allowedPools` fails the node with `runner_pool_not_allowed`.
  The result goes into the JobSpec (`runner: {pool, labels}`, covered by
  the digest and the attestation) and into `tasks.pool` and
  `tasks.req_labels`.
- **At lease**, a runner gets a task only from its own pool and only if
  its labels include every required label.

## Consequences

- A project can be kept on runners inside its network, and an
  organization can enforce that through policy.
- A task that no runner can take stays queued, as before; `run get`
  shows its pool and labels, so the cause is visible.
- A pool's `allowedProjects` is checked when a run starts. Narrowing it
  later does not move tasks of runs already started.
- Existing setups keep working: everything defaults to `default`.

## Alternatives considered

- **Pool on the SandboxTemplate:** a template describes the image and
  isolation, not the network a task may reach. A script and an agent in
  the same zone often use different templates.
- **Labels as the boundary:** a runner declares its own labels, so a
  compromised or misconfigured runner could claim any of them.
- **Unit-admins issuing join tokens for their pools:** useful, but it
  needs scoped admin roles for runners. Join tokens stay org-admin only.
