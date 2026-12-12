# 0044 — Subflows

- Status: Accepted
- Date: 2026-12-12

## Context

DESIGN §8.2 lists a `subflow` node for v0.2: a step that runs another
workflow, at most three levels deep. Teams want it for shared steps
(one security review used by every delivery workflow) and for chains
(an epic workflow that runs a feature workflow per feature). Groundwork
exists: `runs.parent_run_id`, `runs.depth`, and task costs that roll up
the parent chain. Nothing creates a child run.

How other systems do it:

- **GitHub Actions reusable workflows.** The called workflow declares its
  inputs and its `outputs`, mapped from its jobs' outputs; the caller
  reads them like a job's outputs. Nesting is limited (four levels), and
  a nested workflow's token permissions can only stay the same or shrink.
- **Temporal child workflows.** A child is a separate execution with its
  own history. When the parent closes, the default parent close policy
  terminates the child.
- **Argo Workflows** ("workflow of workflows"): a parent submits child
  workflows and acts on their results; parent and child link both ways.

Three constraints come from Bloomery itself. The reconciler is pure
(DESIGN §9.1): it cannot load resources or call the SCM. A run's
configuration is frozen when it starts (§6): editing a workflow later
must not change a running run, including the parts it calls. And a
transaction locks only its own run (ADR 0010); two runs that wake each
other inside their transactions could deadlock.

## Decision

### The node

```yaml
review:
  type: subflow
  workflow: security-review          # a workflow of the same project or of its packs
  with: {target: "${{ nodes['build'].outputs.branch }}"}
  next: done
```

`with` is rendered like an action's `with` and becomes the child's
inputs. The called workflow declares what it returns:

```yaml
kind: Workflow
metadata: {name: security-review}
spec:
  inputs: {target: {type: string, required: true}}
  outputs: {verdict: "${{ nodes['decide'].outputs.decision }}"}
```

`outputs` are rendered when a run succeeds and stored on the run (API
`Run.outputs`); a rendering error fails the run. A subflow node's outputs
are the child run's outputs.

### Frozen with the parent

When a run starts, every workflow its subflow nodes name is resolved in
the same project, with the same run source, and frozen into the parent's
snapshot (`Snapshot.Subflows`, by name, each with its own policy,
profiles and nested subflows). So the child runs the configuration that
existed when the parent started, and the reconciler has all it needs to
create the child without I/O. Starting the run is refused when a called
workflow does not exist, `with` names an input the child does not declare
or leaves out a required one, workflows call each other in a cycle, or
nesting goes deeper than three levels below the top run.

### The child run

When the node starts, the decision creates the child run in the same
transaction (`Decision.StartRuns`):

- same project, `triggeredBy` the person the node runs for, and the
  parent's run source; when that source is untrusted (ADR 0041) every
  child input is untrusted;
- its own branch, starting from the parent's head commit at that moment.
  Its commits stay on its branch: they are not merged into the parent's.
  A child that changes code opens its own merge request;
- `parent_run_id`, `parent_node_id` and `depth` set. Its task costs roll
  up to the parent run and to the subflow node (`rollUpCost`);
- its run ceiling is the lower of its own `budget.runUsdMax` and what the
  parent run and the subflow node may still spend. With nothing left the
  node is `blocked(budget)` instead of starting, as an agent node would be.

The parent's node stays `running` until the child finishes. A succeeded
child makes the node succeed with the child's outputs; a failed or
canceled child fails it with `subflow_failed`, carrying the child's
error. Approvals, signals and budget raises inside the child work as in
any run: they target the child run.

### Ending together, without cross-run locks

A child whose parent run has finished (succeeded, failed or canceled)
cancels itself with `parent run finished`, which is Temporal's default
policy. The reconciler sees the parent's status in the child's state and
the children's status in the parent's state; both are plain reads.

No transaction writes another run. After a decision commits, the worker
wakes the runs it affects: the parent of a child that finished, the
children of a parent that finished. If the process dies between the
commit and that wake, the lease sweeper finds active children of finished
parents and running subflow nodes whose child has finished, and wakes
them.

## Consequences

- One security review, or any shared step, is written once and called
  from many workflows, with its own approvals and audit trail.
- A child's code changes do not reach the parent's branch. Workflows that
  need that must integrate through the repository (the child's merge
  request) for now.
- A parent snapshot grows with the workflows it calls. Three levels and
  one frozen copy per called workflow keep it bounded.
- Metrics count top-level runs only, as before; a child's cost is part of
  its parent's.
