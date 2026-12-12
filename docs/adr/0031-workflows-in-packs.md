# 0031 — Workflows shipped in packs

- Status: Accepted
- Date: 2026-12-12

## Context

A Pack bundles a method so that many projects can adopt it (DESIGN §6.3).
It already carries roles, artifact contracts and a policy layer, and the
resource table lists `Workflow` as living in a project "or inside a Pack".
The process itself is not shipped, though:

- `PackSpec.workflows` is a list of file references that nothing reads.
- Workflows are resolved only at `project/<name>` scope.
- `WorkflowContext` already says a pack's workflows are checked against
  the pack's roles, but no caller does so.

So every project copies the same workflow YAML, and an organization that
wants one issue → pull request process for 200 repositories maintains 200
copies. Starter packs, the next adoption item (BACKLOG), need the opposite:
a team adds one line to its project and gets the process.

The server cannot read file references: `apply` sends resources, not
files, and a server that fetched paths or URLs at admission would need
its own trust rules for them.

## Decision

### Shape

`PackSpec.workflows` holds workflows inline:

```yaml
kind: Pack
metadata: {name: starter, scope: org}
spec:
  version: 1.0.0
  roles: [Author, Reviewer]
  workflows:
    - name: issue-to-pr
      spec:            # a Workflow spec (DESIGN §8)
        start: implement
        nodes: {...}
```

The unused reference form is removed. It was never read, so no stored
resource depends on it.

### Admission

When a Pack is applied:

- Workflow names must be valid resource names and unique within the pack.
- Each spec goes through `ValidateWorkflow` with the **pack's roles**:
  - the graph, expressions and trigger templates are checked;
  - `runBy` and `approvers.role` may only name roles the pack declares.
- Policy is checked on the pack's chain: units, then the pack layer, then
  the workflow and node layers. A pack workflow cannot loosen what is
  above it, just like a project workflow.

Some checks depend on the project and wait for run start:

- The agent profiles, sandbox templates and data plans a pack workflow
  names are resolved from the project's scope. A pack names them, and
  each organization or project defines them. Run start already resolves
  them and fails with `not found` when one is missing.
- The project's own layers (project policy) apply to the pack workflow
  like to any workflow. A violation rejects the run.
- Pack roles reach people through the project's `roleMapping`, as
  approvals already do.

### Resolution

A workflow name in a project resolves to:

1. the project's own `Workflow` of that name, if any;
2. otherwise the first pack in the project's `spec.packs` order that ships
   a workflow of that name.

A project overrides a pack workflow by defining its own of the same name.
This is the project customization of DESIGN §6.3, without a merge.

The same resolution serves all four callers, through one function:

- starting a run;
- `policy explain`;
- issue triggers (ADR 0029), where pack workflows with `triggers.issue`
  count;
- a new read-only RPC, `ResourceService.ListWorkflows(project)`, which
  returns each resolved workflow and where it comes from. The UI's
  Start-run dialog uses it.

### Snapshot

The run freezes the resolved spec as usual. For a pack workflow:

- the workflow revision is the pack's revision;
- `WorkflowGeneration` is the pack's generation;
- the snapshot records `workflowSource: pack/<name>@<version>`, so the run
  and its evidence say which pack version defined the process.

A new pack version reaches new runs only, as with every other resource.

## Consequences

- A starter pack is one Pack resource. A project adopts it with a `packs`
  entry and a role mapping, and can override any workflow by name.
- The 3-way merge of pack upgrades stays a v0.2 item. Overriding replaces
  a whole workflow.
- A pack workflow that names a missing agent profile is only caught at run
  start, with an error naming the profile.
- Pack admission checks workflows against the pack's own chain, not every
  adopting project. A project policy tighter than a pack workflow shows
  up at run start and in `policy explain --workflow`, which resolves pack
  workflows too.
- `PackSpec.workflows` changes type, an incompatible change to a v1alpha1
  field. Nothing read the old form.
