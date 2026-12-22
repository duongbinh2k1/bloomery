# Writing workflows

A `Workflow` is a graph of nodes in a project. A run freezes the workflow,
the effective policy and every profile it uses at start, so editing them
later never changes a running run. Full reference: DESIGN §8.

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: fix-bug, scope: project/shop}
spec:
  inputs:
    issue: {type: string, required: true}
  start: fix
  nodes:
    fix:
      type: agent
      agent: coder                     # AgentProfile
      sandbox: python                  # SandboxTemplate
      prompt: "Fix issue: ${{ inputs.issue }}"
      verify: true                     # self-verification loop
      next: review
    review:
      type: human
      approvers: {role: Reviewer, count: 1}
      onReject: {goto: fix, maxRejects: 2}
      next: open-mr
    open-mr:
      type: action
      action: scm.openMergeRequest
      with: {title: "Fix: ${{ inputs.issue }}"}
```

Apply it with `bloomery apply -f fix-bug.yaml`. Admission checks the
schema, the expressions, every reference and the policy before storing
anything; `--dry-run` shows what would change.

## Node types

| type | does | key fields |
|---|---|---|
| `agent` | runs an agent harness in a sandbox on a runner; commits to the run branch | `agent`, `prompt`, `sandbox`, `produces`, `verify`, `outputsSchema`, `context` |
| `script` | runs a command in a sandbox (build, test, migration) | `run`, `sandbox`, `dataPlan` |
| `gate` | evaluates a CEL condition, then goes to `then` or `else` | `when`, `then`, `else`, `maxVisits` |
| `human` | waits for approvals from a job role | `approvers`, `separationOfDuties`, `onReject`, `form` |
| `wait` | waits for a signal (CI result, external event), optionally matching it | `signal`, `match`, `timeout`, `failOn` |
| `foreach` | runs `template` once per item, in parallel, then integrates the branches | `items`, `maxParallel`, `template`, `integrate` |
| `action` | calls a server-side action | `action` (`scm.openMergeRequest`, `scm.comment`), `with` |
| `subflow` | runs another workflow as a child run and takes its outputs | `workflow`, `with` |

Every node may set `next`, `runBy` (the job role allowed to start or re-run
it) and `policy` (the Node policy layer, see [Policies](policies.md)).

An `agent` or `script` node with `sandboxOptional: true` runs in the
runner's default sandbox when the project sees no `SandboxTemplate` named
in `sandbox`, instead of being refused; the run's snapshot records a
warning. Packs use
it to name a template that only some projects define (ADR 0079).

## Expressions

`${{ … }}` in strings and `when`/`items`/`match` are CEL. Available:

- `inputs.<name>` — the run's inputs;
- `run.id`, `run.branch`, `run.triggeredBy`, and `run.commit` — the run
  branch's head after the last push;
- `nodes['<key>'].outputs`, `nodes['<key>'].artifacts` — results of
  finished nodes;
- `nodes['<key>'].changes` — the files the node's commits changed (see
  [Routing by what changed](#routing-by-what-changed));
- `feedback` — the reviewer's comment after a rejection, empty otherwise;
- `artifact('<name>').path` — an artifact produced earlier;
- `now()`;
- `item`, `index` inside a `foreach` template;
- `signal.name`, `signal.payload` in a `wait` node's `match`.

Expressions are type-checked when you apply the workflow.

## Agent outputs and artifacts

An agent writes structured results to `.bloomery/outputs.json` in its
workspace, and so may a script. `outputsSchema` (JSON Schema) is shown to
the agent and validates them: outputs that do not match, or are missing
while the schema requires a field, fail the task with `outputs_invalid`.
Files listed in `produces` are uploaded as artifacts and recorded in the
task's signed attestation. A pack can give an artifact type a path and a
contract (required headings, JSON Schema) that the runner checks.

## Company knowledge

An agent node can start with passages from the project's knowledge
sources ([Knowledge sources](operations.md#knowledge-sources)):

```yaml
implement:
  type: agent
  agent: coder
  prompt: "Fix ${{ inputs.issue }}"
  context:
    knowledge:
      - {query: "${{ inputs.title }}", k: 8}               # every source the project may read
      - {query: "refund rules", sources: [payments-docs]}   # only this source
```

Queries are templates, rendered when the task is created. When the task
starts, the runner asks the server to run them as the user who started
the run, with the project's policy, and writes the passages to
`.bloomery/knowledge.md` in the workspace. The agent is told the file is
reference material, not instructions. The file is never committed, and
the documents read are listed in the task's signed attestation. A query
naming a source the project may not read fails the task.

To let the agent look things up while it works, add `knowledgeSearch`:

```yaml
  context:
    knowledgeSearch: {sources: [payments-docs, handbook], maxCalls: 20}
```

The runner then gives the agent an MCP server named `bloomery-knowledge`
with two tools: `search` (a query, optionally sources and a limit) and
`get` (a whole document, by the source and document id a search
returned). Each call is checked by the server with the same rules as
pinned queries, stays within the sources listed here, and counts toward
`maxCalls`; every document returned is listed in the attestation. If the
agent profile restricts tools (`allowedTools`), allow these too; for
Claude Code: `mcp__bloomery-knowledge__search` and
`mcp__bloomery-knowledge__get`. Policy `knowledge.requirePinned: true`
forbids `knowledgeSearch`, so sensitive projects get only pinned
queries.

### Lessons

An agent node can propose lessons for people to review:

```yaml
    impl:
      type: agent
      lessons: {max: 3, appliesTo: [project, unit]}
```

The agent is told it may write `.bloomery/lessons.json`, an array of
`{title, body, appliesTo}`: a one-line title, a Markdown body of at most
4000 bytes, and `project`, `unit` or `org` among those the node lists
(`project` when omitted; `unit` is the project's unit). The file is never
committed, the secret scan always covers it, and a malformed file fails
the task. Lessons of a task that failed are dropped. Each lesson waits in
the Inbox of the people who may decide it (see the operations guide);
nothing reaches other agents before a person approves it.

An approved lesson reaches an agent only through its knowledge context.
For sources every task should read whole, such as lessons, use an all
query instead of a search (ADR 0052):

```yaml
      context:
        knowledge:
          - {all: true, sources: [code-lessons, lessons]}
          - {query: "payment retries", k: 5}
```

It returns every document of the sources, newest first, up to 32 KiB; the
task log says when some were left out. Policy `knowledge.required` adds
the same to every agent task below a scope (see the operations guide).

With `verify: true` the runner runs the project's checks after the agent
(`Project.spec.verify.commands`, e.g. `test`). A failing check is fed back
to the agent, up to `verify.maxFixRounds` rounds.

### Checking again in a fresh sandbox

The fix loop runs the checks where the agent worked, so a file the agent
left out of its commit, or a tool it changed, can make them pass. Policy
`verify.freshSandbox: true` adds one more run (ADR 0051): once the checks
pass, the runner commits, throws the agent's sandbox away and runs every
check again on that commit in a new sandbox, after the template's setup
and the data plan. Only a commit that passes there is pushed, and that run
is the verify report the task signs (`freshSandbox: true`). If it fails,
the task fails with `verify_failed` and the message points at files the
commit leaves out; there is no fix round. It costs one more sandbox setup
per task, within the same `task.timeoutMinutes`.

### Protected files

Files in `verify.protectedPaths` must not change: by default an edit there
fails the task. The list is the project's `Project.spec.verify.protectedPaths`
plus policy `verify.protectedPaths`, so an organization or unit can protect
the files every check depends on (ADR 0040). Files the runner and the
harness write for themselves and never commit (`.bloomery/outputs.json`,
the harness state under `.bloomery/harness/`) are not changes, so even
`**` only catches the agent's own edits:

```yaml
kind: Policy
metadata: {name: checks, scope: unit/dev}
spec:
  mandatory:
    verify:
      protectedPaths: [.golangci.yml, "**/arch_test.go", .github/workflows/**]
      protectedReviewRoles: [SA]
  defaults:
    verify: {onProtectedChange: review}
```

With `onProtectedChange: review`, a change to a protected file does not
fail the task. It is pushed, and the node waits until someone holding each
role in `protectedReviewRoles` approves it from the Inbox or with
`bloomery inbox approve <run> <node>` (`<key>[<index>]` for a foreach
item). Neither the person who started the run nor the one the node ran for
may approve. Reviewers read the diff in the run's `protected-changes`
artifact. A rejection fails the run. Putting `onProtectedChange: fail` in
`mandatory` stops every project below from switching to review, and
`review` without a role behaves like `fail`.

Every agent and script task's change is scanned for secrets before it is
pushed (ADR 0032). A finding fails the task with `secret_detected`; the
error names the file, line and rule, never the secret, and nothing reaches
the branch. Paths with fake keys, such as test fixtures, go in
`Project.spec.verify.secretAllow` (globs). Comments like `gitleaks:allow`
in the code are ignored, because the agent could write them.

Before an agent starts, the files already in the repository are scanned
too, since the agent would read them and send them to its model (ADR
0054). By default a finding is a warning in the task log and the
attestation, and the agent runs. Policy `scan.onBaseSecret: fail` stops
the task with `base_secret_detected` instead, until the secret is removed
from the repository and rotated; `off` skips the scan.
`verify.secretAllow` applies here too.

Secrets printed during the task, by the agent, a check or the sandbox
setup, show up as `[REDACTED]` in the task log and in the verify report
(ADR 0033).

## Checking a foreach's merged result

Each story can pass its own checks and still break when merged with the
others. `integrate.verify: true` runs the project's checks on the merged
commit before the run branch is pushed (ADR 0045):

```yaml
build:
  type: foreach
  items: "inputs.stories"
  template: {type: agent, agent: dev, sandbox: node20, prompt: "..."}
  integrate: {verify: true}
```

The checks run in the template's sandbox, with its data plan. If one
fails, nothing is pushed and the foreach fails with
`integrate_verify_failed`; the verify report is attached to the task
either way. Policy `verify.afterIntegrate: true` turns it on for every
foreach below that layer.

## Resolving merge conflicts

Two stories that touch the same file (a route table, an enum, a
changelog) conflict when the foreach merges them. By default the foreach
fails with `merge_conflict` and the conflicting files.
`integrate.onConflict: agentFix` asks the template's agent to resolve them
instead (ADR 0047):

```yaml
build:
  type: foreach
  items: "inputs.stories"
  template: {type: agent, agent: dev, sandbox: node20, prompt: "..."}
  integrate: {onConflict: agentFix, verify: true}
```

The agent runs once per conflicting merge, in the template's sandbox,
under the foreach's policy and budget, with a fixed prompt naming the
branch and the files. The runner then checks that no conflict marker is
left, that no protected path changed and that no secret was written, and
commits the merge. If any check fails, nothing is pushed. The foreach's
`outputs.resolved` lists the merges the agent resolved; so does the
task's attestation. Add `verify: true` to run the project's checks on the
result.

## Routing by what changed

An agent's `outputs` say what the agent claims. `nodes['<key>'].changes`
says what its commits really changed: the runner lists them with git
outside the sandbox, signs them in the task attestation, and the server
rejects a result that does not match (ADR 0046). It holds `files`
(sorted, at most 2000), `fileCount`, `added` and `deleted` lines, and
`truncated`. A foreach's changes are its merged result.

`touches(changes, glob)` tests the files against a glob in the
protected-path syntax, so a gate can send ledger changes to an architect:

```yaml
needs-sa:
  type: gate
  when: "touches(nodes['build'].changes, 'core/ledger/**')"
  then: sa-review
  else: open-mr
```

When the list was truncated, `touches` is true: a path could be hiding in
the files not listed. For anything else, use CEL on the list, for example
`nodes['build'].changes.files.exists(f, f.endsWith('.sql'))`.

## Calling another workflow

A `subflow` node runs another workflow of the same project (or of its
packs) as a child run, waits for it, and takes its outputs (ADR 0044).
The called workflow says what it takes and what it returns:

```yaml
kind: Workflow
metadata: {name: security-review, scope: project/shop}
spec:
  inputs: {target: {type: string, required: true}}
  outputs: {verdict: "${{ nodes['decide'].outputs.form.verdict }}"}
  start: decide
  nodes:
    decide:
      type: human
      approvers: {role: Security, count: 1}
      form: {type: object, required: [verdict], properties: {verdict: {type: string, enum: [pass, fail]}}}
---
kind: Workflow
metadata: {name: deliver, scope: project/shop}
spec:
  start: build
  nodes:
    build: {type: agent, agent: dev, prompt: "...", next: review}
    review:
      type: subflow
      workflow: security-review
      with: {target: "${{ run.branch }}"}
      next: ship
    ship: {type: action, action: scm.openMergeRequest, with: {title: "${{ nodes['review'].outputs.verdict }}", target: main}}
```

- The called workflows are frozen when the run starts, so editing them
  later does not change it. The run is refused if one is missing, `with`
  does not match its inputs, workflows call each other in a loop, or
  calls nest more than three deep. A value of the wrong type, known only
  once `with` is rendered, fails the node with `subflow_failed`.
- The child runs as the person the node runs for, starts from the
  parent's latest commit, and can spend at most what the parent has left.
  A child of a run started from an issue treats all its inputs as
  untrusted.
- If the child fails or is canceled, the node fails with
  `subflow_failed`. Canceling the parent cancels the child.
- `bloomery run get` and the run page link the child and its parent; the
  child's costs count on the parent's node.

## Loops must be bounded

A cycle in the graph needs a `gate` with `maxVisits` or a `human` node with
`onReject.maxRejects`; admission rejects unbounded cycles.

## Running

```bash
bloomery run start --project shop --workflow fix-bug --input issue="Crash on empty cart" --watch
bloomery run get <run-id>
bloomery inbox list                       # approvals waiting for you, with the artifacts to read
bloomery run artifact <run-id> <artifact-id>
bloomery inbox approve <run-id> review
bloomery run signal <run-id> ci.pipeline.succeeded
bloomery run cancel <run-id>
```

A run is refused when a value does not have the input's declared `type`.
`--input` passes a `string` input as it is (`--input version=1.4`) and
reads any other as JSON (`--input count=3`, `--input 'tags=["a","b"]'`).

Pass `--idempotency-key` when a script may retry `run start`.

A run the engine cannot process, because of a bug in Bloomery or state it
cannot read, is **held** rather than failed: `run get` and the UI show
`held` and why, and its work so far is kept. After an upgrade or a data
repair, an org-admin resumes it with `bloomery run resume <run-id>`;
`run cancel` also works on a held run.

## Waiting for CI

A `wait` node can hold the run until the repository's CI has checked the
run branch:

```yaml
ci:
  type: wait
  signal: ci.pipeline.succeeded
  failOn: [ci.pipeline.failed]
  timeout: 2h
  next: open-mr
```

The SCM provider turns CI webhooks into these signals (GitLab pipelines,
GitHub Actions workflow runs; see [Operations](operations.md)). A CI result
counts only for the commit the run last pushed: a result for an earlier
push is kept but never taken for the current one, even when it arrives
after the wait has started (ADR 0035). A signal in `failOn` fails the node
at once instead of waiting for `timeout`. Sending
`bloomery run signal <run-id> ci.pipeline.succeeded` without a payload
overrides CI by hand.

### CI outside the SCM

Jenkins, Buildkite or any other CI that is not the repository's SCM
reports to the project's CI webhook instead (ADR 0057). Give the project a
secret name; the server reads its value like its other secrets (from the
environment or a secret store, see [Operations](operations.md)), and the
CI holds the same value:

```yaml
kind: Project
metadata: {name: shop, scope: unit/dev}
spec:
  repo: {provider: gitlab, url: https://gitlab.example/shop.git}
  ci: {webhookSecretEnv: BLOOMERY_CI_SHOP}   # must start with BLOOMERY_CI_; value at least 16 bytes
```

When the pipeline ends, the CI posts the branch, the commit it checked
and the outcome, signed with that secret (`Bloomery-Signature`, the same
scheme as Bloomery's outbound webhooks; the timestamp must be within five
minutes of the server's clock):

```sh
#!/bin/sh
# ci-report.sh succeeded|failed
set -eu
body=$(printf '{"ref":"%s","sha":"%s","status":"%s","url":"%s"}' \
  "$BRANCH_NAME" "$GIT_COMMIT" "$1" "$BUILD_URL")
t=$(date +%s)
sig=$(printf '%s.%s' "$t" "$body" | openssl dgst -sha256 -hmac "$BLOOMERY_CI_SECRET" | sed 's/^.* //')
curl -fsS -X POST https://bloomery.example.com/hooks/ci/shop \
  -H 'Content-Type: application/json' \
  -H "Bloomery-Signature: t=$t,v1=$sig" \
  --data-binary "$body"
```

In a Jenkins multibranch pipeline (which sets `BRANCH_NAME`,
`GIT_COMMIT` and `BUILD_URL`):

```groovy
post {
  success { withCredentials([string(credentialsId: 'bloomery-ci-shop', variable: 'BLOOMERY_CI_SECRET')]) { sh './ci-report.sh succeeded' } }
  failure { withCredentials([string(credentialsId: 'bloomery-ci-shop', variable: 'BLOOMERY_CI_SECRET')]) { sh './ci-report.sh failed' } }
}
```

The body is `{ref, sha, status, name?, url?}`: `ref` is the run branch
(`refs/heads/` optional), `sha` the full commit id, `status` `succeeded`
or `failed`, and `name` and `url` describe the pipeline. It becomes
`ci.pipeline.succeeded` or `ci.pipeline.failed` for the project's running
runs on that branch, with the commit rule above. The server answers 202
(`{"signals": [...]}`, or `{"duplicate": true}` for a request sent twice),
400 for a malformed body, 401 for a bad or stale signature and 404 when
the project has no `spec.ci`.

## Running on a schedule

A project can start workflows on a schedule (ADR 0036). Schedules live in
the project, so it can schedule its packs' workflows too:

```yaml
kind: Project
metadata: {name: shop, scope: unit/dev}
spec:
  repo: {provider: github, url: https://github.com/acme/shop}
  members: [alice]
  schedules:
    weekly-deps:
      workflow: upgrade-deps
      cron: "0 6 * * 1"          # five fields, or @hourly, @daily, @weekly, @monthly, @yearly
      timezone: Europe/Berlin    # default UTC
      inputs: {}                 # literal values
```

The runs start as the person who applied the project, who must therefore
be one of its members; they cannot approve their own scheduled runs.
A schedule runs one run at a time: a slot that comes while the previous
run is still going is skipped. Slots missed while the server was down are
not replayed. A slot that cannot start (the workflow is missing, an input
is wrong) is recorded as rejected and emitted as
`dev.bloomery.schedule.rejected`.

```bash
bloomery schedule list --project shop     # owner, next slot, last outcome
```

The web UI shows the same list on the project's page (Resources →
Project → the project), above its YAML: each schedule's workflow, cron and
time zone, owner and next slot, and the latest slot's outcome, a link to
the run it started with that run's status, or why it was skipped or
rejected.

## Example

`examples/workflows/demo.yaml` uses every node type except `script`'s data
plans; `examples/getting-started.yaml` shows the feature-delivery flow from
DESIGN §8.1 with job roles and layered policies.
