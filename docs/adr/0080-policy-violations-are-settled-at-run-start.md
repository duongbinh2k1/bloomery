# 0080 — Policy violations are settled when a run starts

- Status: Accepted
- Date: 2026-12-22
- Amends: DESIGN §7.2 (node states), §10.3 (policy algorithm)

## Context

DESIGN §10.3 said a node that violates the policy at run time becomes
`blocked(policy)` until unblocked, and the engine failed it instead. The
state comes from a design in which the policy could change under a running
run. It cannot: a run freezes its policy layers, workflow, profiles and
templates when it starts (DESIGN §3, §9). Nothing an operator applies
reaches the run, so a node blocked on policy would wait forever.
`blocked(budget)` differs: a run's ceiling is raised on the run itself.

Looking at when a violation can still reach a node showed two gaps:

- A higher layer tightened after a workflow was applied turns the
  workflow's own node policy into a violation. Run start merged only the
  layers down to the workflow, so the run started, spent money on earlier
  nodes and failed at that node.
- Admission did not check the policy of a foreach `template`.

## Decision

- Run start merges every node layer, foreach templates included, over the
  run's layers and refuses the run on a violation, as it does for the
  layers above. The same holds for the workflows it calls.
- Admission checks foreach templates like nodes.
- `blocked(policy)` is dropped. A violation the engine still meets fails the
  node with `node_failed`. That takes a server whose policy rules changed
  while the run was active.
- What only the finished JobSpec shows (an agent profile's harness, model,
  tools or skills outside the policy's lists) also fails the node, as
  before (ADR 0012).

## Consequences

- A run that would have failed late is refused at start, with the layer and
  field in the error.
- After tightening a policy, workflows whose nodes set a looser mandatory
  value must be fixed before they run again, even if the run would not have
  reached that node.

## Alternatives considered

- Implement `blocked(policy)` with an unblock call that takes a new policy
  into the snapshot: it breaks the frozen snapshot and the evidence that
  names it, for a case a new run covers.
