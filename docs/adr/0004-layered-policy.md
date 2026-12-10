# 0004 — Two-part layered policy with per-field merge operators

- Status: Accepted
- Date: 2026-12-10

## Context
Organizations want to set limits (turns, budget, tools, isolation, evidence)
high in the tree and let units, packs, projects, workflows and nodes adjust
them only in the safe direction, while still choosing convenient defaults.
Silently clamping a lower layer that asked for more hides mistakes; failing
every apply because of an unrelated lower-level violation blocks operations.

## Decision
- Layers, top to bottom: `org` → `unit/<path>` (one per level) → `pack/<name>`
  (in the project's `spec.packs` order) → `project/<name>` → `workflow/<name>`
  → `node/<key>`. Each scope has at most one Policy resource; pack, workflow
  and node layers come from their `policy` field.
- Each layer has `mandatory` (may only be tightened below) and `defaults` (may
  be overridden below, then clamped to the combined mandatory).
- Every field is registered with one operator (`internal/policy`):
  `ceiling` (min), `floor` (max), `subset` (intersection), `superset` (union,
  never a violation), `stickyTrue` (OR), `ordered` (highest level). Unknown
  fields and wrongly typed values are rejected.
- A lower mandatory value that is looser than the combined value above is a
  **violation**. The combined value stays the stricter one, and the violation
  records the field, the offending layer and the layer that set the limit.
- Admission rejects the violations raised by the layers the applied resource
  brings (the Policy's own layer; a Project's pack and project layers; a
  Workflow's workflow and node layers; a Pack's own layer). Pre-existing
  violations elsewhere do not block it; `policy explain` shows them, and the
  engine will block the affected node at task creation (M2+).
- A mandatory field with no default takes the mandatory value. Defaults that
  exceed mandatory are clamped and flagged `clamped` in explain.

## Consequences
- Errors point at a field and two layers ("agent.maxTurns: project/core-gl sets
  60, looser than 40 set by unit/dev-center (ceiling)").
- Tightening a high layer never fails because of existing lower layers; those
  become visible violations instead of silent behaviour changes.
- Explain output is deterministic and golden-tested (20 scenarios).
- Complex conditions (`spec.rules[]` in CEL) are not implemented yet; see BACKLOG.

## Alternatives considered
- One policy document with "final" markers: harder to explain per field and to
  merge lists.
- Clamp silently instead of rejecting: hides misconfiguration.
- Reject any violation anywhere in the chain on every apply: one bad lower
  layer would block all changes above it.
- OPA/Rego for everything: powerful but opaque explain output, and a second
  language next to CEL.
