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
  or project defines its own `coder` profile, for example. A template the
  workflow marks `sandboxOptional` may be missing: the node then runs in
  the runner's default sandbox (ADR 0079).
- A run is refused if the workflow uses a role the project neither has as
  a job role nor maps in `roleMapping`.
- A project overrides a pack workflow by applying its own `Workflow` of the
  same name. With several packs, the first in `spec.packs` wins.
- The run records which pack version defined it (`pack/starter@1.0.0`);
  the UI's Start run dialog shows it too.

## Check rules

The files your checks read, such as a lint configuration, architecture
rules or a duplication threshold, normally sit in the repository the agent
edits, so an agent asked to make the checks pass can loosen them. A pack
can ship them instead (ADR 0050). Push a directory of rule files:

```bash
bloomery check-rules push ./rules/go-service --as admin
```

It prints the bundle's digest. Pin it in the pack and apply the pack:

```yaml
kind: Pack
metadata: {name: go-service, scope: org}
spec:
  version: 1.1.0
  checkRules: {digest: "sha256:3f2a…"}
```

Every run of a project that uses the pack mounts the files read-only at
`/bloomery/check-rules/go-service`; `$BLOOMERY_CHECK_RULES` holds
`/bloomery/check-rules`. Point the project's verify commands at them:

```yaml
kind: Project
spec:
  packs: [{name: go-service, version: "^1.1"}]
  verify:
    commands:
      lint: golangci-lint run --config $BLOOMERY_CHECK_RULES/go-service/golangci.yml
```

- A run keeps the rules it started with. To change them, push the new
  files and apply the pack with the new digest; the pack's revision
  history records who did.
- The agent can read the rules but cannot change them, and the files are
  never in its commit. Applying a pack whose digest the server does not
  hold is rejected.
- The rules need a container sandbox such as `docker`. The `process`
  sandbox cannot keep a mount read-only, so it refuses the task.

## Holdout checks

An agent that sees every test can pass them by fitting the code to them
rather than by being right. A QA team can keep some checks out of the
agent's sight (ADR 0058). Push a directory of hidden tests and a script
that runs them:

```bash
bloomery holdout push ./qa/holdout --as admin
```

Pin the printed digest in a pack the QA team owns, with the command:

```yaml
kind: Pack
metadata: {name: qa, scope: org}
spec:
  version: 1.0.0
  holdout:
    digest: "sha256:9c1e…"
    run: sh $BLOOMERY_HOLDOUT/run.sh
```

After every agent task of a project that uses the pack, and after its own
checks pass, the runner checks out the task's commit in a new sandbox and
runs the command there, with the files mounted read-only at
`/bloomery/holdout/qa` (`$BLOOMERY_HOLDOUT`). The agent's sandbox is gone
by then, and no agent's sandbox ever mounts them.

- Only whether the command passed is kept: the task log says `passed` or
  `failed`, and the attestation records the same. The output is
  discarded, so neither this agent nor a later one learns the tests.
- A failure fails the task with `holdout_failed` and nothing is pushed.
  The agent gets no fix round. Run the holdout on the commit yourself to
  see why.
- The script runs in the commit's work tree, so it can copy its tests
  next to the code (`cp -r $BLOOMERY_HOLDOUT/tests ./hidden_test`) before
  running them.
- Like check rules, holdouts need a container sandbox.

## The starter pack

`examples/starters/` ships seven processes for common work, in three packs
grouped by what a project has to supply (ADR 0075). A project lists the
packs whose needs it meets in `spec.packs`:

| Pack | Workflows | The project supplies |
|---|---|---|
| `starter` (`starter-pack.yaml`) | `fix-issue`, `upgrade-deps`, `refresh-docs`, `migrate-framework` | an `AgentProfile` named `coder`, `roleMapping` for `Author` and `Reviewer`, `verify.commands` (at least `test`) |
| `starter-quality` (`quality-pack.yaml`) | `raise-test-coverage`, `fix-scanner-finding` | the same, plus `verify.commands.coverage` and `verify.commands.scan` |
| `starter-review` (`review-pack.yaml`) | `review-mr` | `coder` and a `Reviewer` mapping; an SCM that takes comments |

| Workflow | What it does | Inputs |
|---|---|---|
| `fix-issue` | An agent resolves an issue with the self-verification loop, a reviewer approves, a pull request opens. Labelling a GitHub or GitLab issue `bloomery` starts it. | `title`, `details` |
| `upgrade-deps` | An agent upgrades dependencies with the project's package manager (majors under a new module path included), fixes what breaks and lists the upgrades in `docs/upgrades.md`; same review and pull request. | `packages` (optional) |
| `refresh-docs` | An agent checks the documentation against the code and fixes what is wrong, missing or gone. Source, test, build, dependency and CI files are protected paths: editing one fails the task. Review, pull request. | `scope` (optional) |
| `migrate-framework` | An agent writes `docs/migration-plan.md` (Scope, Steps, Behaviour changes, Risks) and the steps as outputs, without touching code; a reviewer approves the plan (or rejects it with comments); an agent carries it out with the self-verification loop and marks each step done; review; pull request. | `from`, `to`, `details` |
| `raise-test-coverage` | An agent adds tests until the project's `coverage` check passes. A gate reads the files the task really changed (ADR 0046): only test files go to `review`; anything else goes to `scope-review`, so the reviewer knows the code under test moved. | `target`, `notes` |
| `fix-scanner-finding` | An agent fixes one finding until the project's `scan` check passes, with a test when the finding is about behaviour. Scanner settings and ignore lists are protected paths; suppression comments are forbidden in the prompt. Labelling an issue `bloomery-finding` starts it. | `finding` (the report as the scanner printed it: text, JSON or SARIF), `title` |
| `review-mr` | An agent reviews a merge request's diff against the target branch, with read tools only (and Write for its outputs), and writes a verdict, findings (severity, path, line, title, detail) and a Markdown comment under an `outputsSchema`. A reviewer confirms (the same person may ask and confirm), then `scm.comment` posts it on the merge request. Nothing is pushed. | `mergeRequest` (number), `diff`, `title`, `description` |

What the packs enforce, and where:

- Every workflow ends at a human review by the `Reviewer` role with
  separation of duties (except `review-mr`'s confirmation), and a
  rejection sends the agent back with the comment as `feedback`, twice at
  most.
- `raise-test-coverage` and `fix-scanner-finding` require their check
  through the node's `verify.requiredChecks`. The command, and so the
  coverage bar and the scanner, is the project's: verify commands come
  from the JobSpec, out of the agent's reach. A project without the
  command fails the agent task with `check_missing`.
- Rules for one workflow sit in its node policy, not in the pack's: a
  pack's policy layer applies to every run of a project that adopts it.
  `review-mr` narrows `agent.allowedTools` under `defaults`, so a
  narrower organization list still wins.
- `review-mr` takes the diff as an input: the sandbox has no git history
  and no SCM credentials, so whoever starts the run passes `git diff
  main...branch`, `gh pr diff` or `glab mr diff`. It reviews merge
  requests that target the default branch.

To adopt them, copy `examples/starters/`, set `repo.url` and the verify
commands in `my-project.yaml`, and drop the packs you cannot supply. The
agents of `starter` and `starter-quality` run in a `SandboxTemplate` named
`toolchain` when the project sees one (your language and tools in its
image), and in the runner's default sandbox otherwise. A project that
needs different protected paths or another prompt overrides the workflow
with its own of the same name.

The [Quickstart](quickstart.md#5-use-the-starter-pack-on-your-repository)
walks through it with the mock agent. With a real agent, each workflow ran
on the small projects in `examples/real-run/starters` (Claude Code on
DeepSeek behind LiteLLM, 2026-12-13; costs as LiteLLM settled them):

| Workflow | Case | Agent tasks | Cost | Result |
|---|---|---|---|---|
| `raise-test-coverage` | `settle.go` of a Go library, bar 85% | 1 (76 s) | $0.032 | package coverage 55.7% → 88.6%, tests only; one test skipped to document a bug it found |
| `fix-scanner-finding` | `go vet` copylocks: a mutex copied by a value receiver | 1 (47 s) | $0.018 | pointer receiver and a test that hangs without the fix |
| `refresh-docs` | `docs/usage.md` with five stale statements | 1 (35 s) | $0.019 | all five fixed, nothing else touched |
| `migrate-framework` | `log` → `log/slog` in a Go command | 2 (137 s + 62 s) | $0.082 | three-file migration with a command-level test; plan approved first time |
| `review-mr` | a merge request with a non-atomic `add_many` | 1 (41 s) | $0.019 | the blocker, a mutated argument and the missing test, posted as a comment |

## The consistent-delivery pack

`examples/packs/consistent-delivery/` is a reference for building one
feature with several agents in parallel without the code drifting apart
(ADR 0053):

| Workflow | What it does |
|---|---|
| `deliver-feature` | An agent writes `docs/design.md` (Context, Shared pieces, Stories), an Architect approves it, an agent builds only the shared pieces, the stories run in parallel from that commit and are merged one at a time (an agent repairs conflicts, the checks run on the merged commit), an agent merges what the stories duplicated, CI passes, a Reviewer approves, a pull request opens. Inputs: `feature`, `details`. |
| `architecture-health` | An agent reports duplication, large files and dependency cycles in `docs/architecture-health.md` and makes up to three small clean-ups; an Architect approves the pull request. Schedule it weekly in the project. |

What keeps the stories consistent:

- every story starts after the foundation, so the shared pieces exist;
- policy requires the `reuse-first` skill (search before writing, extend
  instead of copying, follow the surrounding patterns) in every agent
  profile;
- policy requires the checks `test`, `lint` and `duplication` after every
  agent task and on the merged stories;
- the pack's rule files (a jscpd configuration and `file-size.sh`) are
  mounted read-only, so no agent can loosen them.

To adopt it, push the rules and the skill, apply the pack with your
project, and have a second admin approve the skill:

```bash
bloomery check-rules push examples/packs/consistent-delivery/rules --as admin
bloomery skill push examples/packs/consistent-delivery/skills/reuse-first --scope org --version 1.0.0 --as admin
bloomery apply -f examples/packs/consistent-delivery/ --as admin
bloomery skill approve reuse-first --scope org --as carol
```

[Keeping many agents consistent](consistency.md) explains each mechanism
and how to use them without the pack.

`project.yaml` shows what a project supplies: a `coder` profile that loads
`reuse-first`, `roleMapping` for Author, Architect and Reviewer, the three
verify commands, and the weekly schedule. Runners need a container
sandbox for the rules, and the CI step needs your SCM's webhooks
([Waiting for CI](workflows.md#waiting-for-ci)).

## Versioning

Publishing a new pack version is applying the resource with a new
`spec.version`. Projects pick it up on their next run when it satisfies
their constraint; running runs keep the snapshot they started with.
`bloomery policy explain` shows the pack layer as `pack/<name>`.
