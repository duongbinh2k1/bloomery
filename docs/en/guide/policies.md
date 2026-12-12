# Policies

Policies limit what workflows may do. They come in layers, from broad to
narrow:

```
Organization → Unit (→ sub-units) → Pack → Project → Workflow → Node
```

Each `Policy` resource (and the `policy` block of a pack, workflow or node)
has two parts:

- **`mandatory`** — limits every lower layer may only *tighten*. A lower
  layer that loosens one is rejected when it is applied, with the field and
  both layers named. Nothing is clamped silently.
- **`defaults`** — starting values a lower layer may change, always within
  `mandatory`.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Policy
metadata: {name: baseline, scope: org}
spec:
  mandatory:
    agent: {allowedHarnesses: [claude-code], maxTurns: 50}
    sandbox: {minIsolation: container, egressAllow: [gateway, git]}
    evidence: {required: true}
    budget: {runUsdMax: 100}
  defaults:
    task: {timeoutMinutes: 30}
    verify: {maxFixRounds: 3}
```

## How layers combine

Each field has one merge operator:

| operator | meaning | fields |
|---|---|---|
| `ceiling` | the lowest number wins | `agent.maxTurns`, `task.timeoutMinutes`, `verify.maxFixRounds`, `budget.runUsdMax`, `budget.nodeUsdMax`, `skills.maxRiskTier`, `skills.maxActive` |
| `floor` | the highest number wins | `approval.minApprovers` |
| `subset` | lists can only shrink | `agent.allowedHarnesses`, `agent.allowedTools`, `models.allowed`, `sandbox.egressAllow`, `mcp.allowedServers`, `skills.allowed` |
| `superset` | lists can only grow | `verify.requiredChecks`, `verify.protectedPaths`, `verify.protectedReviewRoles`, `approval.requiredForNodeTypes`, `artifacts.required`, `skills.required` |
| `stickyTrue` | once true, stays true | `verify.required`, `approval.separationOfDuties`, `evidence.required` |
| `ordered` | can only move to a stricter level | `sandbox.minIsolation` (`process < container < microvm`), `verify.onProtectedChange` (`review < fail`) |

The effective policy is computed when a run starts (and again for each task,
adding the Node layer) and frozen into the run.

## See where a value comes from

```bash
bloomery policy explain --project core-gl --workflow feature-delivery
```

prints every field, its effective value, and the layer that set it and the
layer that limits it.

## Examples

- `examples/getting-started.yaml` — organization, unit and project layers.
- `examples/negative/project-loosens-max-turns.yaml` — a project raising
  `maxTurns` above its unit's limit; `bloomery apply` rejects it.

Budgets: when a node or run reaches its USD ceiling it becomes
`blocked(budget)`, a `budget.exceeded` event is emitted, and a project owner
can raise the ceiling with `bloomery inbox raise-budget` (never above
`mandatory`).
