# 0025. Governed skill and MCP server registry

- Status: proposed
- Date: 2026-12-11
- Milestone: v0.2

## Context

DESIGN §6.1 declares `Skill` and `McpServer` resources at org, unit and
project scope, and §12.4 says the runner hands skills and MCP configuration
to the harness. In v0.1 only the names exist: `SkillSpec` is a bare `ref`,
the JobSpec lists skill names without content or digests, and nothing
fetches a bundle (BACKLOG). The `claude-code` harness can already install
skills and MCP config it is given (ADR 0014).

Enterprises adopting agents treat skills as a supply chain, much like
packages: Anthropic's enterprise guidance asks for an internal registry
with an owner, a pinned version and a review per skill, role-based
bundles, evaluation before rollout and a separate reviewer from the
author; artifact vendors (JFrog, Cloudsmith, AWS Agent Registry) ship
skill registries with checksums, deny rules, approval and audit; MCP
guidance converges on "registry as catalogue, gateway as enforcement",
pinning servers by digest and tool-definition hash and re-reviewing when
either changes. Recall also degrades as the number of active skills
grows, so "every skill everywhere" is not an option.

Departments differ: finance, payments and platform teams each need their
own skills, some skills must be shared across departments, and some (for
example secure coding) must be present everywhere.

## Decision

**Departments are Units.** No new tenancy concept. A `Skill` or
`McpServer` at `unit/<path>` is visible to that unit's subtree and its
projects; org scope is visible everywhere.

**Skill resource (v1alpha2 fields, additive).**

```yaml
kind: Skill
metadata: {name: payments-api-standard, scope: unit/fintech/payments}
spec:
  source: oci://registry.internal/skills/payments-api-standard   # or git+https://…//path?ref=<commit>
  version: 1.4.0
  digest: sha256:…            # required outside project scope
  owners: [alice, unit:payments/platform]   # a user, or a group (see As built)
  description: How payment APIs are designed and reviewed here.
  sharedWith: [unit/fintech/lending]    # read-only visibility to other subtrees
  sunset: 2027-06-30          # optional; see lifecycle
```

- **Name resolution** walks project → enclosing units → org; the nearest
  scope wins, then `sharedWith` grants. A name required by a higher
  layer's policy (`skills.required`) cannot be shadowed: admission rejects
  a lower-scope skill with that name.
- **Publishing.** Applying or changing a Skill at unit or org scope
  creates a revision in state `pending`. Admission fetches the bundle,
  checks the digest, validates `SKILL.md` front matter and size limits,
  scans for secrets and derives a **risk tier**: 0 instructions only,
  1 ships scripts, 2 references MCP servers or network endpoints. The
  revision becomes `approved` when an owner other than the author
  approves it in the inbox (separation of duties); tier 0 at project scope
  is approved on apply. On approval the server copies the bundle into the
  artifact store, so runners and sandboxes never need registry or git
  access.
- **Lifecycle.** `approved` → `deprecated` (new runs get a warning) →
  past `sunset` admission rejects new references. Running runs keep their
  frozen digest (DESIGN §3.3).
- **Delivery.** The run snapshot records `name → digest` for every skill
  the agent profiles reference. The JobSpec carries name and digest; the
  runner fetches the bundle from the server by digest and passes it to
  `Harness.Prepare`. The task attestation lists the skill digests as
  resolved dependencies.

**Policy fields (DESIGN §10).**

| Field | Operator | Meaning |
|---|---|---|
| `skills.allowed` (exists) | subset | Skills an agent may load |
| `skills.required` | superset | Skills every agent profile in scope must load |
| `skills.maxRiskTier` | ceiling | Highest tier usable in scope |
| `skills.maxActive` | ceiling | Cap on skills per agent (default 20) |
| `mcp.allowedServers` (exists) | subset | MCP servers an agent may use |

**MCP servers.** `McpServerSpec` gains `image`/`digest` (stdio servers run
as pinned artifacts), `toolPins` (sha256 of each tool's name, description
and input schema) and `owners`, with the same pending → approved flow.
The runner, outside the sandbox, runs an **MCP gateway**: the sandbox sees
one loopback MCP endpoint per allowed server; the gateway checks
`tools/list` against `toolPins` (a mismatch fails the task and raises an
audit event), injects credentials from the runner (never into the
sandbox), and logs every call into the task's evidence. Remote MCP
servers are reached by the gateway, so sandbox egress stays closed.

**Usage and quality.** Process metrics (ADR 0022) gain per-skill usage,
acceptance rate and cost of runs that loaded it; the UI gets a Skills
catalog (owners, versions, tier, state, where used). A Pack may ship
`evals` for its skills; running them is a v0.3 item.

## As built

- **Step A1 (bundles):** `pkg/skill` packs a directory into a canonical
  tar (sorted paths, modes 0644/0755, no timestamps or owners) so equal
  content has an equal digest; it requires a `SKILL.md` whose front matter
  has a valid `name` and a `description`, at most 200 files and 4 MiB, no
  symlinks. `bloomery skill push <dir> --scope S [--version V]` uploads it
  (`ResourceService.PushSkillBundle`, stored in the artifact store under
  `skills/sha256/<hex>.tar`) and applies a Skill named after the front
  matter, pinned to the digest. An admission hook rejects a Skill whose
  digest has no stored bundle or whose bundle names another skill.
  `spec.ref` is informational until the server fetches OCI or git
  sources.
- **Step A2 (snapshot):** starting a run resolves each skill of the agent
  profiles it uses to the nearest visible Skill and freezes `name → digest`
  in the snapshot; a missing Skill or one without a digest rejects the run.
  The JobSpec's `agent.skills` is `[{name, digest}]`.
- **Step A3 (runner):** `RunnerService.FetchSkillBundle(task, lease,
  digest)` returns a bundle only to the leaseholder and only if the task's
  JobSpec names that digest. The runner checks the bytes against the
  digest and the SKILL.md name, hands the files to `harness.Prepare`, and
  lists `{name, digest}` under `skills` in the task attestation's
  predicate. Any failure fails the task with `skill_failed`. JobSpec
  entries without a digest (runs started before A2) are skipped with a
  warning.
- **Step B (review and policy):**
  - On push the server refuses a bundle with likely secrets (private keys,
    cloud and SaaS tokens, credentials in URLs; findings name file and line,
    never the value) and records the bundle in `skill_bundles` with a
    derived risk tier: 1 if it ships scripts (executable bit, script
    extension or shebang), 2 if a script reaches the network or the
    manifest's `allowed-tools` names MCP or web tools, else 0.
  - Approval is per `(scope, name, digest)` in `skill_approvals`, so a new
    bundle needs a new approval and re-pushing approved bytes does not. The
    approver must be in `spec.owners` (or, with none, allowed to apply
    resources at the scope) and must not be the bundle's pusher or the
    author of the Skill's current revision. Tier 0 at project scope is
    auto-approved. Push and approval each write audit and an outbox event
    (`dev.bloomery.skill.pushed`, `dev.bloomery.skill.approved`).
  - Starting a run refuses a Skill that is pending, past `sunset`, or whose
    bundle was not pushed to this server; `deprecated` is recorded in the
    snapshot's warnings. A Skill not visible by scope is found through
    `sharedWith` naming a scope the project sees; more than one match is an
    error.
  - `skills.required` (superset), `skills.maxActive` (ceiling, default 20)
    and `skills.maxRiskTier` (ceiling) are checked when a task is created,
    with the tier frozen in the snapshot.
  - CLI: `bloomery skill approve`, `bloomery skill list`.
- **Group owners and shadowing:**
  - Bloomery has no team resource, and adding one would duplicate units
    (the alternative rejected below). An owner entry is a user id,
    `unit:<path>` (that unit's admins) or `project:<name>` (that project's
    owners). Admission rejects any other `prefix:` form.
  - A Skill is rejected when a policy layer strictly above its scope
    (org, enclosing units, and for a project its packs) lists the name in
    mandatory `skills.required`. The reverse is checked too: a Policy at
    org or unit scope may not require a name already defined by a Skill
    below it. A pack's requirement is checked only when the Skill is
    applied.

- **UI:** a Skills page lists every Skill with its risk tier, review state,
  bundle (digest, files, size, pusher) and owners, with an Approve button
  where the caller may approve. `ListSkills` reports `can_approve` per
  Skill using ApproveSkill's own rules, and pending Skills the caller may
  approve appear in the Inbox next to run decisions (and in its count).
  The server checks again on approve.
  `GetSkillBundle` returns the current bundle's files (each cut to 64 KiB,
  1 MiB in all; binary files by size only) with what each file adds to the
  tier, so reviewers read what they approve in the Inbox, on the Skills
  page (expand a row) or with `bloomery skill show`.
- **Step C (MCP gateway):**
  - `McpServerSpec` gains `toolPins` (tool name → hex sha256 of the JCS
    form of name, description and input schema; `bloomery mcp pin <url>`
    prints them) and `description`. Admission checks transport fields
    (http needs an http(s) URL; stdio a command) and that pins are only set
    on http servers.
  - A run freezes every McpServer its profiles list (nearest scope); the
    JobSpec's `agent.mcpServers` is `[{name, transport, url|command,
    toolPins}]`.
  - The runner starts one gateway (runner.yaml `mcpGateway.listen` /
    `advertise`) when a task first needs it. Each task gets a random route
    `/mcp/<token>/<server>`, released when the task ends; the gateway's
    address is added to the sandbox's egress allowlist. It forwards
    streamable HTTP (JSON and server-sent events), passes only protocol
    headers from the sandbox and adds credentials from
    `mcpServers.<name>.headersFromEnv` (missing env fails the task,
    `mcp_failed`).
  - With pins set: `tools/call` of an unpinned tool is refused before it
    reaches the server; a `tools/list` answer with a new or changed tool is
    replaced by a JSON-RPC error. Either fails the task after the agent
    stops, before anything is pushed (`mcp_pin_mismatch`). The task
    attestation's predicate counts calls and errors per server and tool.
  - stdio servers keep running inside the sandbox, without credentials and
    without egress. Not yet: pinned images for stdio servers, approval of
    McpServer changes, raising an audit event on a pin mismatch beyond the
    failed task.

## Consequences

- Skills become auditable supply-chain artifacts: who published, who
  approved, which digest each task used.
- Departments get their own skills without new tenancy, and the org can
  still force a baseline.
- Admission now does network I/O (fetching bundles). It runs outside the
  resource advisory lock and is retried; a failed fetch leaves the
  revision `pending` with a reason.
- The runner grows an MCP gateway. Harnesses that cannot point MCP at a
  loopback URL get no MCP.
- Schema change: `SkillSpec` and `McpServerSpec` gain fields; existing v0.1
  manifests stay valid at project scope (digest optional there).

## Alternatives considered

- **Use an external registry product as the source of truth.** Rejected
  as a requirement (G2: Postgres only), but `source: oci://` works with
  JFrog, Cloudsmith or any OCI registry, so they can sit in front.
- **Client-side allowlists only.** Rejected: guidance and incidents show
  config edits bypass them; enforcement belongs in the gateway outside the
  sandbox.
- **A separate tenancy (spaces/teams) for skills.** Rejected: duplicates
  the Unit tree, its admins and its policy layers.
- **Auto-approve everything that passes scanning.** Kept only for tier 0
  at project scope; scripts and tool access need a human.

## Follow-up

- Review of McpServer changes is decided in
  [ADR 0027](0027-mcp-server-review.md).
- A task failed with `mcp_pin_mismatch` is audited as `mcp.pin_mismatch`
  and emits `dev.bloomery.mcp.pin_mismatch` (task, run, the servers the
  JobSpec named, the runner's message) in the completion transaction.
- Fetching Skill bundles from git and OCI, and stdio MCP servers as
  pinned images, are decided in
  [ADR 0076](0076-skill-sources-and-mcp-images.md).
