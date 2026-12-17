# 0079 — Optional sandbox templates

- Status: Accepted
- Date: 2026-12-17

## Context

A pack workflow names its agent profiles, sandbox templates and data
plans, and they resolve from the adopting project's scope at run start
(ADR 0031). A missing one refuses the run. That suits the agent profile,
which every project must supply, but not the sandbox: most projects are
happy with the runner's default image, and some need their own toolchain.

So the starter packs (ADR 0075) name no template, and a project that needs
one, such as python-tabulate needing pytest in `examples/real-run/oss`,
must copy the whole workflow to override it, or change the runner's
default image for every project on that runner. A copied workflow no
longer follows the pack's updates.

## Decision

A node of type `agent` or `script` may set `sandboxOptional: true` next to
`sandbox: <name>`:

- **Admission:** a project workflow's reference check skips an optional
  template. `sandboxOptional` without `sandbox`, or on another node type,
  is invalid.
- **Run start:** if the project sees a `SandboxTemplate` of that name, it
  is frozen into the snapshot as before. If not, it is left out, and the
  run records the warning `SandboxTemplate "<name>" is not visible from
  project <p>: nodes that name it as optional run in the runner's default
  sandbox` in its snapshot's `warnings`, as a deprecated skill does.
- **JobSpec:** a node whose optional template is not in the snapshot gets
  `sandbox.template: ""`, as a node with no template does; policy
  (`sandbox.minIsolation`, `egressAllow`) applies unchanged. A required
  template missing from the snapshot still fails the node.

The decision is made once, at run start: defining the template later
changes new runs only (snapshots are immutable, DESIGN §3).

The starter packs use it: the agents of `starter` (1.2.0) and
`starter-quality` (1.1.0) name `toolchain` as optional. `starter-review`
does not: its agent only reads.

## Alternatives considered

- **A fallback name on the reference** (`sandbox: toolchain|default`):
  packs only ever need "this one, else the runner's", and a second name
  would also have to be resolved, frozen and explained.
- **Optional for every reference kind:** a missing agent profile has no
  sensible default, and a missing data plan would silently run the checks
  without their data. Only the sandbox has a natural default.
- **Defaults declared on the pack** (`Pack.spec.sandbox`): resolution
  would depend on which pack a workflow came from, and a project
  overriding the workflow would lose it.

## Consequences

- A project gets its toolchain by defining one `SandboxTemplate` and keeps
  following the pack's workflow.
- A misspelt optional name runs in the default sandbox instead of failing;
  the warning in the run's snapshot is the only sign. Pack authors pick a name and
  document it, as the starter packs do with `toolchain`.
