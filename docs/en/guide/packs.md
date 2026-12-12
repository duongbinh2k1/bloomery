# Packs

A `Pack` bundles a method — job roles, artifact contracts, policy, and
references to workflows, agent profiles and skills — so that many projects
can adopt it and stay in step. Reference: DESIGN §14.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.1
  roles: [PM, Architect, Dev]
  artifactTypes:
    - name: spec
      path: docs/spec.md
      schema: {requiredHeadings: ["Problem", "Acceptance criteria"]}
    - name: design
      path: docs/design.md
      schema: {requiredHeadings: ["Context", "Decision"]}
  policy:
    mandatory: {agent: {maxTurns: 30}, verify: {required: true}}
```

## Using a pack in a project

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Project
metadata: {name: core-gl, scope: unit/dev-center/team-a}
spec:
  repo: {provider: gitlab, url: https://gitlab.example.com/fin/core-gl.git}
  jobRoles: {BA: [alice], SA: [bob, carol], Dev: [dave]}
  packs:
    - name: speckit
      version: "^1.2"                 # semver constraint
      roleMapping: {PM: BA, Architect: SA, Dev: Dev}
```

Admission checks that:

- the pack exists at a version satisfying the constraint;
- every mapped pack role exists in the pack, and every target is one of the
  project's job roles;
- the pack's policy does not loosen any layer above it. The pack sits
  between the units and the project, so a project cannot loosen what the
  pack requires either.

## Artifact contracts

A node that lists an artifact type in `produces` gets its path from the
pack. After the agent finishes, the runner checks the contract (required
Markdown headings, or a JSON Schema for JSON files); a violation is fed
back to the agent like a failing test, within `verify.maxFixRounds`.

## Workflows in a pack

A pack can ship whole processes. A project that lists the pack runs them
by name, with the pack's roles mapped to its own (ADR 0031):

```yaml
kind: Pack
metadata: {name: starter, scope: org}
spec:
  version: 1.0.0
  roles: [Author, Reviewer]
  workflows:
    - name: fix-issue
      spec:                      # a Workflow spec, as in Writing workflows
        start: implement
        nodes: {...}
```

- Admission checks each workflow against the pack's roles (`runBy`,
  `approvers.role`) and against the policy above the pack.
- Agent profiles, sandbox templates and data plans named in a pack workflow
  are looked up from the project when a run starts, so each organization
  or project defines its own `coder` profile, for example.
- A run is refused if the workflow uses a role the project neither has as
  a job role nor maps in `roleMapping`.
- A project overrides a pack workflow by applying its own `Workflow` of the
  same name. With several packs, the first in `spec.packs` wins.
- The run records which pack version defined it (`pack/starter@1.0.0`);
  the UI's Start run dialog shows it too.

## The starter pack

`examples/starters/starter-pack.yaml` ships two processes:

| Workflow | What it does |
|---|---|
| `fix-issue` | An agent resolves an issue with the self-verification loop, a reviewer approves, a pull request opens. Labelling a GitHub issue `bloomery` starts it. Inputs: `title`, `details`. |
| `upgrade-deps` | An agent upgrades dependencies with the project's package manager, fixes what breaks and lists the upgrades in `docs/upgrades.md`; same review and pull request. Input: `packages` (optional). |

A project adopting it supplies an `AgentProfile` named `coder`, maps
`Author` and `Reviewer`, and sets `verify.commands` so changes are tested
before review. `examples/starters/my-project.yaml` does the first two and
shows where `verify.commands` goes; the
[Quickstart](quickstart.md#5-use-the-starter-pack-on-your-repository)
walks through it.

## Versioning

Publishing a new pack version is applying the resource with a new
`spec.version`. Projects pick it up on their next run when it satisfies
their constraint; running runs keep the snapshot they started with.
`bloomery policy explain` shows the pack layer as `pack/<name>`.
