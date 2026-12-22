# Bloomery — Architecture Design

> **Canonical version.** Vietnamese translation: [`../vi/DESIGN.md`](../vi/DESIGN.md). Any change must update both files in the same commit.
>
> Document version: 0.1 (implementation draft) · Date: 2026-12-10
> Project name: **Bloomery** (an ancient iron furnace: raw ore goes in, workable iron comes out). CLI `bloomery`, alias `blm`. API group `bloomery.dev`.

## Table of contents

1. Overview and goals
2. Settled assumptions and open questions
3. Design principles
4. Overall architecture
5. Technology
6. Resource model
7. Domain model and lifecycle
8. Workflow DSL
9. Workflow engine (Postgres-native)
10. Layered policy
11. Identity, authorization, approval
12. Runner and execution protocol
13. Sandbox
14. Sandbox data (DataProvider)
15. Agent harness
16. Model gateway and budget
17. Verification
18. Branching strategy and SCM integration
19. Evidence (attestation)
20. Audit log
21. Events and webhooks
22. Observability and process metrics
23. Plugin system
24. API
25. CLI
26. Repository layout
27. Configuration and deployment profiles
28. Threat model
29. Testing strategy
30. v0.1 scope and out of scope
31. ADR list
32. Glossary

---

## 1. Overview and goals

Bloomery is an **open-source framework for orchestrating AI-assisted software development processes under organizational control**. It provides:

- **Orchestration:** define multi-step workflows made of AI agents, scripts, humans, conditional gates, loops, parallel branches and waits on events.
- **Governance:** layered policy following the org tree (lower layers may only tighten), approvals by job role, budget ceilings.
- **Safe execution:** agents run in isolated sandboxes close to the source code, with network blocked by default and short-lived credentials.
- **Proof:** every result comes with signed evidence (in-toto/DSSE), a hash-chained audit log and measurable process metrics.

### Goals

| ID | Goal |
|---|---|
| G1 | Small, stable core. Every external integration (agent, sandbox, SCM, model, signing, storage) is a plugin behind a versioned interface. |
| G2 | Production requires only **PostgreSQL**. No dependency on Temporal, Kafka or K8s. |
| G3 | `bloomery dev` runs the whole system on a laptop with one command (embedded Postgres). |
| G4 | Prefer open standards: MCP, Agent Skills, AGENTS.md, CloudEvents, CEL, OpenTelemetry, in-toto, SLSA, OCI. |
| G5 | Durable engine: a server crash or restart never loses or duplicates a step. Multiple server replicas run safely at the same time. |
| G6 | Don't trust the agent: "trusted" results only come from components outside the agent's reach. |

### Non-goals (whole project)

- Not an AI agent. Bloomery orchestrates existing agents.
- Not a CI/CD replacement. Bloomery calls and waits on CI; it does not build a general build/deploy pipeline.
- Not an IDE or a per-developer chat UI.

---

## 2. Settled assumptions and open questions

The assumptions below are settled so implementation can start right away. Changing one requires updating this document and recording an ADR.

| # | Assumption | Impact if changed |
|---|---|---|
| A1 | First users are **platform teams at self-hosting enterprises**. Defaults lean towards safety and governance over convenience. | Changes policy and sandbox defaults |
| A2 | Core language: **Go**. UI: **TypeScript + React**. Plugin SDK: Go first, TS/Python later. | Entire codebase |
| A3 | Runners run on **Linux** in v0.1. Windows/Hyper-V later. | SandboxProvider |
| A4 | Reference SCMs: **local git** (dev/test) and **GitLab**. GitHub in v0.2. | SCMProvider |
| A5 | Reference agents: **mock** (deterministic, for tests) and **Claude Code**. Codex/goose in v0.2. | AgentHarness |
| A6 | Target scale for v0.1: up to ~500 users, ~200 concurrent tasks, one Postgres cluster. | Scheduler design |

Open questions (not blocking v0.1):

- Q1: Which specific compliance certifications (ISO 27001, SOC 2, industry regulations) should drive audit feature priority?
- Q2: Is a fully air-gapped mode needed as early as v0.2?
- Q3: License: **Apache-2.0** (decided at M9; `LICENSE` in the repository root).

---

## 3. Design principles

1. **The core owns semantics, plugins own integrations.** The core defines how runs/nodes/tasks execute, how policy merges, and what evidence looks like. Anything that touches an external system is a plugin.
2. **Declaration first, code second.** Most users only write YAML (workflows, policies, packs). Code is only needed to build plugins.
3. **Immutable snapshots.** When a run is created, its workflow, effective policy, packs, skills, the agent profiles, sandbox templates and data plans it references, and the repository's `baseCommit` are "frozen". Later configuration changes do not affect running runs.
4. **Don't trust the agent.** Agents run in a sandbox. Signing keys, root credentials and meaningful verification results all live outside the sandbox.
5. **Every state transition is transactional.** State changes, outbox events and audit records are written in the same Postgres transaction.
6. **Idempotent at every boundary.** Every command from runners and from the API carries an idempotency key.
7. **Deliberate flexibility.** Extend only through the defined extension points (section 23); no ad-hoc "configurability".

---

## 4. Overall architecture

```
                     ┌───────────────────── CONTROL PLANE (bloomery server) ─────────────────────┐
 Users      ──OIDC──▶│  Web UI ── Connect API (gRPC + JSON)                                   │
 CLI / CI   ────────▶│     │                                                                  │
                     │  Resource Store ── Admission (schema, policy, authz)                   │
                     │  Engine: Reconciler + Scheduler + Timers                               │
                     │  Policy Engine (merge + CEL)   AuthZ   Budget   Evidence   Audit       │
                     │  Outbox Dispatcher (webhook, event sinks)                              │
                     │  Plugin Host (builtin + go-plugin gRPC)                                │
                     │  PostgreSQL  ·  ArtifactStore (fs / S3)                                │
                     └──────────▲─────────────────────────────────────────┬───────────────────┘
                                │ Runner API (Connect, outbound-only from runner)│ SCM API, inbound webhooks
 ┌──────── EXECUTION PLANE (bloomery runner) ────────┐                       ▼
 │ Runner daemon (holds signing key, credentials) │               GitLab / local git / CI
 │   └─▶ Single-use sandbox (SandboxProvider)     │                       ▲
 │        git workspace · agent harness           │──── push branch ──────┘
 │        build/test · egress proxy allowlist     │
 └───────────────────────┬────────────────────────┘
                         ▼
               MODEL GATEWAY (plugin: passthrough / LiteLLM)
               per-task virtual key · budget ceiling · usage
                         ▼
                 LLM provider / self-hosted model
```

There are three planes with three different trust models:

| Plane | Trust | Holds |
|---|---|---|
| Control plane | High | State, policy, server signing key, audit |
| Runner daemon | Medium | Runner signing key, short-lived credentials. Never runs agent code |
| Sandbox | **Untrusted** | Agent code, the assigned source code. No keys, no root credentials |

---

## 5. Technology

| Area | Choice | Notes |
|---|---|---|
| Language | Go ≥ 1.25 | One `bloomery` binary for server, runner, CLI and dev |
| API | Connect RPC (`connectrpc.com/connect`), protobuf managed with `buf` | Serves gRPC, gRPC-Web and JSON/HTTP from the same definitions |
| HTTP | `net/http` stdlib | |
| DB | PostgreSQL ≥ 16, `pgx/v5` driver, queries generated with `sqlc` | |
| Migration | `pressly/goose` (embedded in the binary), forward-only | |
| Embedded Postgres (dev/test) | `fergusstrange/embedded-postgres` | Dev and production use the same dialect |
| Expressions | `google/cel-go` | Gate conditions, templates, policy |
| Out-of-process plugins | `hashicorp/go-plugin` (gRPC) | |
| Signing | `crypto/ed25519` (stdlib), DSSE implemented per spec | Sigstore is a Signer plugin in v0.2 |
| Logging | `log/slog` | JSON in production |
| Tracing/metrics | OpenTelemetry Go SDK | |
| CLI | `spf13/cobra` | |
| Resource schema | Go struct → JSON Schema (`invopop/jsonschema`), validated with `santhosh-tekuri/jsonschema` | Schemas are exported for IDE completion |
| UI | React + TypeScript + Vite, client generated from proto (`@connectrpc/connect-web`) | UI is built statically and embedded in the binary via `embed` (as built, M8: `make web` builds `web/` into `internal/webui/dist`; the server serves it on every non-API GET path with a strict CSP and no credentials, while every API call it makes authenticates with the session cookie of ADR 0021) |
| Test | `testing` stdlib, `testify/require`, embedded Postgres, `testcontainers-go` for the Docker sandbox | |

---

## 6. Resource model

All configuration is a declarative **resource**, Kubernetes-style:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata:
  name: feature-delivery
  scope: project/core-gl        # org | unit/<path> | project/<name>
  labels: {team: core}
spec: { ... }
```

### 6.1 Kinds in v0.1

| Kind | Scope | Description |
|---|---|---|
| `Organization` | — | Root of the tree. One Organization per installation |
| `Unit` | org/unit | A node in the org tree (center, department, team). Arbitrarily nested |
| `Project` | unit | Bound to one repo. Has owners, members, job roles, budget, verify configuration, schedules (ADR 0036), a chat channel for approval requests (ADR 0037) |
| `Policy` | org/unit/project | Policy at one layer (section 10) |
| `Pack` | org/unit | Methodology bundle: role definitions, artifact types, workflow templates, policy, skills (section 6.3) |
| `Workflow` | project or inside a Pack | Process graph definition (section 8) |
| `AgentProfile` | org/unit/project | Harness + model + tools + MCP servers + skill references |
| `SandboxTemplate` | org/unit/project | Image or snapshot, resources, isolation level, caches |
| `DataPlan` | project | Data plan for the sandbox (section 14) |
| `RunnerPool` | org/unit | A pool of runners and which projects may use it; names unique in the organization (ADR 0042) |
| `Skill` | org/unit/project | Reference to an Agent Skills directory (SKILL.md) packaged as OCI or in git |
| `McpServer` | org/unit/project | Declares an allowed MCP server |
| `Webhook` | org/unit/project | Event subscription |
| `PluginInstall` | org | Installs an external plugin (OCI ref + digest + configuration + allowed env names); loaded by the server at start when signed by a key in `pluginTrust` (ADR 0024) |

### 6.2 Storage and versioning

- Table `resources(id, kind, scope, name, generation, spec jsonb, status jsonb, labels jsonb, created_at, updated_at, deleted_at)`, unique `(kind, scope, name)`.
- Every `spec` change increments `generation` and writes an (immutable) row to `resource_revisions`. Runs reference a specific revision.
- `bloomery apply -f` performs an upsert. `--prune` deletes resources no longer present in the file set (GitOps).
- An apply whose `spec` and `labels` are unchanged (compared in JCS form) is a no-op: no new generation, revision, audit entry or event. Delete is a soft delete (`deleted_at`); applying the same `(kind, scope, name)` again revives the row with the next generation. Both are naturally idempotent.
- An Organization, Unit or Project that still contains live resources cannot be deleted. The scope a resource names must exist when it is applied. There is one live Organization, and Project names are global (scopes refer to `project/<name>`).
- Each apply or delete writes the resource, its revision, an audit entry (section 20) and an outbox event (`dev.bloomery.resource.applied` / `.deleted`) in one transaction. Resource writes are serialized with an advisory lock so admission sees a stable set of resources.
- **Admission pipeline** on apply:
  1. Validate the kind's JSON Schema.
  2. Semantic validation: workflow graph is valid, references exist, CEL expressions compile.
  3. Authorization check (authz).
  4. Policy check: a lower-layer `Policy` must not loosen the `mandatory` section of a higher layer. Violations are **rejected**, never silently clamped.
  5. Plugin admission hook (optional).
- Each kind's schema is exported with `bloomery schema export` for IDE integration.

### 6.3 Pack

```yaml
kind: Pack
metadata: {name: speckit, scope: org}
spec:
  version: 1.2.0
  roles: [PM, BA, Architect, Dev, QA]
  artifactTypes:
    - name: spec
      path: docs/spec.md
      schema: {requiredHeadings: ["Goals", "Acceptance criteria"]}
  workflows:                      # inline Workflow specs (ADR 0031)
    - {name: feature, spec: {start: ..., nodes: {...}}}
  agentProfiles: [ ... ]
  skills: [ {ref: oci://registry/skills/api-standard@sha256:...} ]
  policy: { mandatory: {...}, defaults: {...} }
  checkRules: {digest: "sha256:..."}   # rule files the checks read (ADR 0050)
  holdout: {digest: "sha256:...", run: "sh $BLOOMERY_HOLDOUT/run.sh"}   # checks agents never see (ADR 0058)
```

- A project uses a pack via `spec.packs: [{name: speckit, version: "^1.2", roleMapping: {PM: BA, Dev: Dev}}]`.
- Workflows shipped in a pack (ADR 0031) are checked at pack admission against the pack's roles and the policy chain above the pack. A workflow name in a project resolves to the project's own `Workflow` first, then to the first pack in `spec.packs` order that ships it; a project overrides a pack workflow by defining its own. Agent profiles, sandbox templates and data plans a pack workflow names resolve from the project's scope at run start; a node with `sandboxOptional: true` runs in the runner's default sandbox when the project sees no template of that name, and the run's snapshot records a warning (ADR 0079). A run is refused if a role the workflow uses is neither a project job role nor mapped. The snapshot records `workflowSource: pack/<name>@<version>`; the workflow revision and generation are the pack's. `ListWorkflows` returns what a project can run and where each comes from. The starter packs in `examples/starters/` (ADR 0075) are `starter` (`fix-issue`, `upgrade-deps`, `refresh-docs`, `migrate-framework`), `starter-quality` (`raise-test-coverage`, `fix-scanner-finding`, which require the project's `coverage` and `scan` checks) and `starter-review` (`review-mr`); rules for one workflow sit in its workflow and node layers, since a pack's layer applies to every run of an adopting project.
- Pack upgrades use a 3-way merge: old upstream, new upstream, and the project's customizations. Conflicts are reported for a human to resolve. (Full implementation in v0.2. v0.1 only needs version pinning.)

### 6.4 Skills, MCP servers and knowledge (v0.2: ADR 0025, 0026)

Agents draw on four kinds of company knowledge, each with its own resource:

| Knowledge | Resource | How it reaches the agent |
|---|---|---|
| Procedures (standards, checklists) | `Skill` | Bundle frozen by digest in the snapshot, installed by the harness |
| Reference documents (wiki, specs, ADRs) | `KnowledgeSource` | Pinned passages at task creation, or search through the runner's MCP gateway |
| Live systems (tracker, CMDB) | `McpServer` | Runner-side MCP gateway, credentials never in the sandbox |
| Lessons from runs | `KnowledgeSource` with connector `lessons` | Proposed by an agent, served only after a person approves |

- **Departments are Units.** A skill, MCP server or knowledge source at `unit/<path>` is visible to that subtree; `sharedWith` grants other subtrees read access. Nearest scope wins on a name clash, except for names a higher layer requires (`skills.required`).
- **Governed publishing.** Unit- and org-scoped skills and MCP servers are pinned by digest, scanned, given a risk tier and approved by an owner other than the author before use; they can be deprecated and sunset.
- **Permission-aware retrieval.** Queries carry the run's principal; results are filtered in the index by scope, policy, the document ACL mirrored from the source and data classification. Every passage read is listed in the task attestation.
- **New policy fields:** `skills.required`, `skills.maxRiskTier`, `skills.maxActive`, `knowledge.allowedSources`, `knowledge.maxClassification`, `knowledge.requirePinned`.
- **As built (ADR 0025 steps A and B):** `bloomery skill push <dir>` uploads a canonical bundle and applies a Skill pinned to its digest, keeping its owners and sharing; the server refuses bundles that look like they hold secrets and derives a risk tier (0 instructions, 1 scripts, 2 network or MCP). A bundle is usable once an owner other than its pusher and the Skill's author approves it (`bloomery skill approve`, or the Skills page and Inbox in the UI, which show the bundle's files; `bloomery skill show` prints them), except tier 0 at project scope. `sharedWith` makes a Skill visible to other units or projects; `deprecated` warns and `sunset` refuses new runs. The run snapshot freezes `name → {digest, riskTier}`; `skills.required`, `skills.maxActive` and `skills.maxRiskTier` are checked when a task is created; the runner fetches only bundles its leased JobSpec names (`FetchSkillBundle`), checks them against the digest, installs them through the harness and lists them in the task attestation.
- **As built (ADR 0025, owners and shadowing):** a Skill's owners may be users, `unit:<path>` (that unit's admins) or `project:<name>` (that project's owners). A Skill may not shadow a name that a policy layer above its scope requires in mandatory `skills.required`, and a Policy may not require a name already defined below it.
- **As built (ADR 0025 step C):** an `McpServer` may carry `toolPins` (`bloomery mcp pin`); a run freezes each server the profiles use and the JobSpec carries its URL or command and pins. The runner fronts http servers with an MCP gateway: one random per-task URL per server, credentials from runner.yaml added outside the sandbox, the gateway's address added to the sandbox egress allowlist, unreviewed tools refused, a changed tool list replaced by an error and the task failed with `mcp_pin_mismatch`; the task attestation counts calls per server and tool. stdio servers run in the sandbox without credentials.
- **As built (ADR 0027):** a run may use an McpServer only once the digest of its spec (owners and description left out) is approved by an owner other than the author of its current revision (`bloomery mcp approve`, or the Inbox); a new URL, command or set of pins needs a new review.
- **As built (ADR 0076, Skill sources):** a Skill may name `source: {git: {url, commit, path}}` (a full commit id, never a branch) or `source: {oci: registry/repo:tag|@sha256:…}` with the `digest` it resolves to. The API's `Apply` fetches it on the server, outside the resource lock and only once per `(digest, source)`, rebuilds the canonical bundle and refuses the apply unless the digest matches (naming the one it got), so a moved tag can never change what a digest names; the bundle then gets the push checks (secret scan, risk tier) and the applier counts as its pusher. Admission accepts a Skill with a source only if the server recorded fetching that digest from it (`skill_bundle_sources`). server.yaml `skills.sources` lists the allowed hosts (none: off; plain http only on loopback) and binds credentials (secret names, ADR 0038) to hosts; runners and sandboxes still fetch bundles from the server by digest. The snapshot, the JobSpec's `agent.skills[]` and the task attestation carry `source`; `bloomery skill list` and the AI inventory show it.
- **As built (ADR 0076, stdio MCP images):** a stdio `McpServer` may name an `image` pinned by digest (`<repo>[:tag]@sha256:…`), with `command` as its arguments, plain `env` and its own `egress` (`host:port`); the approval digest covers all four, and `toolPins` are allowed. The runner starts it next to the sandbox through the optional `sandbox.StdioAttacher` (§23; docker: read-only, no capabilities, no mounts, no network or its own internal network and egress proxy, never the sandbox's network) and its MCP gateway bridges HTTP to the helper's stdin and stdout, so pins, counts and the agent's single URL work as for http servers. Credentials come from runner.yaml `mcpServers.<name>.envFromSecrets` and reach the helper only. A sandbox without the interface fails the task as `unsupported` before the agent starts. The attestation's `mcpServers[].source` is the image (an http server's: its URL). `bloomery mcp pin --image <ref> [-- args]` lists its tools.
- **As built (ADR 0026 step A):** a `KnowledgeSource` (org, unit or project; `sharedWith` as for skills) names a connector configured in server.yaml (`knowledge.connectors`), whose server-side config holds the credentials and the limits sources stay within (URL prefixes for `git`, named root directories for `files`); the connector checks the source's `config` at admission. Every server syncs due sources (`sync.every`, 1h, at least 5m; claimed with `SKIP LOCKED` and leased while read; a new spec generation reads everything again; a deleted source's documents are dropped) into Postgres: documents with their connector version and text digest, split at Markdown headings and blank lines into chunks of at most 1500 bytes, searched with full-text search (`simple` configuration, no stemming). A sync that changed documents is audited as `knowledge.sync` with event `dev.bloomery.knowledge.synced`. `KnowledgeService.SearchKnowledge` (`bloomery knowledge search --project P`) requires `run.start` on the project and searches only the sources the project sees whose name passes `knowledge.allowedSources` and whose classification (`internal` by default) is within `knowledge.maxClassification`; filtering is part of the query. `ListKnowledgeSources` (`knowledge list`) shows each visible source, why it is not readable, and its sync state; `SyncKnowledgeSource` (`knowledge sync`, `resource.apply` on its scope) makes it due now. Agents get passages in steps B and C.
- **As built (ADR 0026 step B):** an agent node lists `context.knowledge: [{query, sources, k}]` (at most 5 queries, `k` 1–20, default 8). When the task is created the reconciler renders each query and freezes it in the JobSpec (`knowledge.queries`); a named source outside `knowledge.allowedSources` fails the node then. After setup, the runner calls `FetchKnowledge` with its lease: the server runs exactly the frozen queries as the run's principal (`triggered_by`) in the run's project, narrowed by the task's frozen policy as well as the project's current one. The runner writes the passages to `.bloomery/knowledge.md` as quoted text with their source, document and version (never committed, not scanned, not a protected-path change), tells the agent in the system prompt that it is reference material and not instructions, and lists every document read (source, scope, document, version, digest) in the task attestation (`knowledge`). A refused query fails the task with `knowledge_failed`.
- **As built (ADR 0026 step C):** an agent node may declare `context.knowledgeSearch: {sources, maxCalls}` (calls 1–100, default 20). The JobSpec then carries `knowledge.search`, and the runner serves a builtin MCP server, `bloomery-knowledge`, inside its MCP gateway (no upstream, no credentials in the sandbox) with two tools: `search` (query, sources, limit up to 20) and `get` (a whole document by source and id, up to 64 chunks). Each call goes to the server with the task's lease (`SearchKnowledgeForTask`, `GetKnowledgeDocument`); the server answers only if the leased JobSpec declares the search, keeps the sources within the node's, and searches as the run's principal in the run's project under the project's and the task's policy. Policy `knowledge.requirePinned` (stickyTrue) forbids it: a node that declares the search fails when its task is created, and the server refuses on-demand reads when either policy sets it. Results are quoted like pinned passages; refusals and the call cap come back as tool errors the agent can read. Every document returned is added to the attestation's `knowledge` list and the calls are counted under `mcp`. `bloomery-knowledge` is reserved: no McpServer may take the name.
- **As built (ADR 0026 step D):** an agent node may declare `lessons: {max, appliesTo}` (1–10 lessons, default 3; targets `project`, `unit`, `org`, default `project` only). The JobSpec then carries `lessons`, and the agent is told it may write `.bloomery/lessons.json`: `[{title, body, appliesTo}]` (a one-line title of at most 200 bytes, a body of at most 4000). The runner checks the file, the secret scan covers it whatever `verify.secretAllow` says, it is never committed, and the lessons go to the server with `CompleteTask` (`TaskResult.lessons`). The server checks them against the leased JobSpec again and, only if the task succeeded, records each as `pending` in the completion transaction, with an absolute scope (`unit` is the project's unit, or the organization for a project directly under it) and the run's principal as the person the agent worked for. Whoever may apply resources at that scope decides (`bloomery lesson approve|reject`, `KnowledgeService.ApproveLesson`/`RejectLesson`, or the Inbox); for a lesson shared beyond its project, not the person the agent worked for. Rejecting an approved lesson withdraws it; a rejected lesson stays rejected. Approved lessons are served by KnowledgeSources with the builtin connector `lessons` at the lesson's scope (no config; the name cannot be configured in server.yaml), one document per lesson, synced right after each decision; so sharing, classification, policy and attestation work as for any source. Members of the project and those who may decide see a lesson (`ListLessons`). Proposals and decisions are audited as `knowledge.lesson.propose` and `knowledge.lesson.decide`, with events `dev.bloomery.knowledge.lesson.proposed`, `.approved` and `.rejected`.
- **As built (ADR 0052):** a `context.knowledge` entry may set `all: true` with `sources` instead of `query` (no `k`): the server returns every document of those sources the project may read, source by source in the order listed, newest first, whole documents, up to 32 KiB of text (`KnowledgeResult.all`, `sources`, `omitted_documents`); a document that does not fit is left out and counted. Policy `knowledge.required` (superset) adds such a query over its sources before the node's own, for every agent task in scope, so the approved lessons of a scope reach every run without a matching query. The runner writes them under "Every document of …" in `.bloomery/knowledge.md` and the attestation lists them like search results.

---

## 7. Domain model and lifecycle

### 7.1 Runtime entities

```
Run 1───* NodeInstance 1───* Task (attempt) 1───1 TaskResult
 │              │                                   │
 │              └──* Approval                       └──1 TaskAttestation
 └──1 RunSnapshot (workflow rev, effective policy, pack/skill digests)
```

- **Run:** one execution of a workflow.
- **NodeInstance:** one activation of a node. Unique key `(run_id, node_key, visit, item_index)`. `visit` increments each time a loop returns to that node; `item_index` is for foreach.
- **Task:** a unit of work sent to a runner (`agent` and `script` nodes, and the system task `integrate`). A node can have several tasks due to retries.

### 7.2 States

**Run:** `pending → running → succeeded | failed | canceled`. Sub-state: `paused` (when blocked by budget or paused by a user).

**NodeInstance:**

```
pending ─▶ ready ─▶ running ─┬─▶ succeeded
                             ├─▶ failed
                             ├─▶ waiting_approval ─▶ succeeded | rejected
                             ├─▶ waiting_signal   ─▶ succeeded | failed(timeout)
                             └─▶ blocked(budget) ─▶ ready (when unblocked)
any ─▶ canceled · skipped (branch not taken)
```

**Task:** `queued → leased → running → succeeded | failed | canceled`. An expired lease goes back `→ queued` (incrementing `lease_count`). Exceeding `maxLeaseCount` gives `failed(lost)`.

### 7.3 Main tables (sketch)

```sql
runs(id uuid pk, project_id, workflow_rev_id, snapshot jsonb, status, inputs jsonb,
     triggered_by, parent_run_id null, depth int, branch text,
     budget_usd numeric, cost_usd numeric, created_at, started_at, finished_at, version int)
node_instances(id, run_id, node_key, visit int, item_index int null, parent_node_id null,
     type, status, outputs jsonb, error jsonb, cost_usd, budget_usd,
     ready_at, started_at, finished_at, version int,
     unique(run_id,node_key,visit,item_index))
tasks(id, node_id, run_id, kind, status, jobspec jsonb, jobspec_digest,
     runner_id null, lease_expires_at null, lease_count int, attempt int,
     idempotency_key unique, result jsonb, cost_usd, created_at, finished_at)
approvals(id, node_id, user_id, decision, comment, created_at, unique(node_id,user_id))
signals(id, run_id, name, payload jsonb, consumed_by_node null, created_at)
run_wakeups(run_id pk, due_at)          -- a timer is a wakeup with a future due_at (section 9.2)
artifacts(id, run_id, node_id, task_id, name, path, sha256, size, store_uri, media_type, content bytea null)
idempotency_keys(actor, method, key, request_hash, response jsonb, created_at, pk(actor,method,key))
attestations(id, subject_kind, subject_id, predicate_type, envelope jsonb, digest, created_at)
outbox(id bigserial, event_type, subject, payload jsonb, created_at, dispatched_at null)
audit_log(id bigserial, org_id, ts, actor, action, target, data jsonb, prev_hash, hash)
runners(id, pool_id, name, public_key, labels jsonb, capabilities jsonb, version,
     last_seen_at, status, credential_hash)
```

Every state table has a `version` column for optimistic locking.

- `node_instances` uses `UNIQUE NULLS NOT DISTINCT (run_id, node_key, visit, item_index)`, so a NULL `item_index` cannot be duplicated. This requires **PostgreSQL ≥ 15**.
- `artifacts.content` holds small artifacts the server generates itself (such as `retro-<node>.md`) until an `ArtifactStore` plugin exists.
- There is no separate `timers` table: a timer is a `run_wakeups` row with a future `due_at`.

---

## 8. Workflow DSL

### 8.1 Full example

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: Workflow
metadata: {name: feature-delivery, scope: project/core-gl}
spec:
  inputs:
    requirement: {type: string, required: true}
    stories: {type: array, items: {type: object}}
  policy:                         # Workflow policy layer
    defaults: {task: {timeoutMinutes: 45}}
  start: spec
  nodes:
    spec:
      type: agent
      runBy: BA                   # job role allowed to trigger/re-run
      agent: ba-writer            # AgentProfile
      prompt: |
        Write a specification for the requirement: ${{ inputs.requirement }}
        ${{ feedback != "" ? "Previous feedback: " + feedback : "" }}
      produces: [spec]            # artifact type from the pack
      next: check-spec

    check-spec:
      type: gate
      when: "'spec' in nodes['spec'].artifacts && nodes['spec'].outputs.openQuestions == 0"
      then: design
      else: spec
      maxVisits: 3                # exceeded → gate node failed → run failed

    design:
      type: agent
      runBy: SA
      agent: sa-designer
      prompt: "Design based on ${{ artifact('spec').path }}"
      produces: [design]
      next: review-design

    review-design:
      type: human
      approvers: {role: SA, count: 2}
      separationOfDuties: true    # whoever triggered the previous node may not approve
      onReject: {goto: design, maxRejects: 2}
      next: build

    build:
      type: foreach
      items: "nodes['design'].outputs.stories"   # the stories the design node listed
      maxParallel: 3
      integrate: {strategy: sequential, onConflict: fail}   # section 18
      template:
        type: agent
        runBy: Dev
        agent: dev-java
        prompt: "Implement story ${{ item.id }}: ${{ item.title }}"
        verify: true              # enable the self-verification loop (section 17)
      next: integration-test

    integration-test:
      type: script
      run: "make integration-test"
      sandbox: java-integration
      dataPlan: core-gl-seed
      next: wait-ci

    wait-ci:
      type: wait
      signal: ci.pipeline.succeeded
      failOn: [ci.pipeline.failed]  # CI results count only for the run branch's head (ADR 0035)
      timeout: 2h
      next: open-mr

    open-mr:
      type: action
      action: scm.openMergeRequest
      with: {title: "${{ inputs.requirement }}", target: main}
```

As built, `inputs`: starting a run (by hand, on a schedule or from an issue or ticket) is refused when a required input is missing, an input is not declared, or a value does not have the declared `type` (`items`, a JSON Schema, holds the elements of an `array`); every problem is reported with its path. `integer` takes any whole number. `bloomery run start --input key=value` passes the value of a `string` input as it is and reads any other as JSON.

### 8.2 Node types in v0.1

| type | Runs on | Meaning |
|---|---|---|
| `agent` | runner | Runs an agent harness in a sandbox. Optional `verify` |
| `script` | runner | Runs a command in a sandbox |
| `gate` | server | Evaluates CEL, branches to `then`/`else` |
| `human` | server | Waits for approval or input (`form` with JSON Schema: approved through `SubmitForm` with matching values, which become `outputs.form`) |
| `wait` | server | Waits for a signal (API or inbound webhook), with timeout; a `failOn` signal fails it |
| `foreach` | server | Creates a child NodeInstance per item, bounded parallelism, then integrates |
| `action` | server (plugin) | Calls a plugin action (`scm.openMergeRequest`, `scm.comment`…). Approval requests reach chat without an action node (ADR 0037) |
| `subflow` | server | Runs another workflow as a child run and takes its outputs, max depth 3 (ADR 0044) |

New node types are registered through the `NodeType` plugin interface (section 23).

As built (M7), `foreach`: `items` is evaluated once when the node starts and must be a list (at most 100 items); it is kept in the node's `outputs.items`. Each item gets a child NodeInstance with the foreach's key and visit, its `item_index` and `parent_node_id`, running the `template` (agent or script) with `item` and `index` in scope; children beyond `maxParallel` wait as `pending`. A failed child fails the run. Once every child succeeded the foreach enqueues one `integrate` task; when it succeeds the foreach succeeds with `outputs.results` (the children's outputs in item order) and `outputs.merged`. An empty list succeeds at once. Children are not visible in `nodes[...]` (the foreach is); their node attestations are named `<key>#<visit>[<index>]`. Children share the foreach's key, so `budget.nodeUsdMax` caps the foreach as a whole. The mock harness sees a child as `<key>[<index>]` and looks that step up before `<key>`.

As built (ADR 0044), `subflow`: `workflow` names a workflow of the same project or its packs and `with` (templates, rendered when the node starts) becomes the child run's inputs. Every called workflow is resolved when the calling run starts and frozen into its snapshot (`Snapshot.Subflows`, recursively); starting the run is refused when one is missing, `with` leaves out a required input or names an undeclared one, workflows call each other in a cycle, or nesting goes deeper than three levels. A template renders to text, which is read as JSON for an input that is not a `string` (`with: {count: "${{ inputs.count }}"}`). Templates nested in a list or map stay text. A literal of the wrong type refuses the run; a rendered input of the wrong type fails the node with `subflow_failed`. The decision that starts the node creates the child run in the same transaction: same project, `triggeredBy` the node's, the parent's run source (an untrusted source makes every child input untrusted), base commit the parent's head, and a run ceiling of the lower of the child's `budget.runUsdMax` and what the parent may still spend on the node (none left blocks the node on budget). The node is `running` until the child ends: when it succeeds the node succeeds with the child's `outputs`; when it fails or is canceled the node fails with `subflow_failed`. A child whose parent has finished cancels itself ("parent run finished"). No transaction writes another run: the worker wakes the parent and children of a run that finished after its commit, and the sweeper wakes those a crash left waiting. Task costs count on the child's node and run and on every parent subflow node and run. A workflow's `outputs` (name → template) are rendered when a run succeeds and stored on it (`Run.outputs`); a rendering error fails the run.

### 8.3 Expressions

- Every expression is **CEL**. Template strings use `${{ <cel> }}`.
- Built-in variables:
  - `inputs`
  - `run` (id, branch, triggeredBy)
  - `nodes['<key>']` (outputs, artifacts, status of the node's **most recent run**, and `changes`: `{files, fileCount, added, deleted, truncated}`, what its latest succeeded task's commits changed, listed by the runner with git outside the sandbox and attested; ADR 0046)
  - `item`, `index` (inside foreach)
  - `feedback` (comments from a rejection)
  - `signal` (inside a wait's `match`)
- Extension functions: `artifact(name)`, `now()`, `touches(changes, glob)` (true when a changed path matches the protected-path glob, or when the list was truncated past 2000 files, so it fails closed; ADR 0046) (plus CEL's built-in `duration()`). Plugins may register more. `now()` and `artifact()` read values passed into the evaluation, so evaluating an expression never does I/O.
- Use CEL's own operators where they exist: `'spec' in nodes['spec'].artifacts` tests for an artifact, and `feedback` is always declared (`""` when there is no feedback), so test it with `feedback != ""`. (`has()` only accepts field selections, and a member `exists(name)` would clash with CEL's `exists` macro; see ADR 0005.)
- Expressions are compiled and type-checked at admission. Evaluation has a cost limit (CEL cost limit) to guard against overly heavy expressions.

### 8.4 Graph validity rules (checked at admission)

- `start` exists. Every `next/then/else/goto` points to an existing node.
- A node inside a cycle must be bounded: a gate with `maxVisits` or a human with `maxRejects`. Precisely: every cycle must pass through a bounded edge, which is a `then`/`else` of a gate with `maxVisits` or the `onReject.goto` of a human with `maxRejects`. A human's `next` is not bounded.
- Terminal nodes are nodes without `next`. At least one terminal node must be reachable from `start`. A gate is never terminal: it needs both `then` and `else` and has no `next`.
- `runBy`/`approvers.role` must be a role defined in the pack or project: the project's `jobRoles` for a project workflow, the pack's `roles` for a pack workflow.
- A node may only set the fields of its type (e.g. `when` on an agent node is rejected). A foreach `template` is an `agent` or `script` node without `next`; its expressions may use `item`/`index`.
- Every expression and template is compiled in its context (section 8.3); gate `when` and wait `match` must be `bool`. Node and workflow `policy` layers may only use registered policy fields (section 10.4).
- `triggers.issue` (ADR 0029) may only fill declared `string` inputs, with templates whose only variable is `issue` (`number, title, body, url, author, actor, labels`), and must fill every required input.

---

## 9. Workflow engine (Postgres-native)

### 9.1 Model: reconciler

The engine does **not** run workflow code as a "durable function". It is a **reconciler**: given a run's current state (NodeInstances, tasks, approvals, signals, timers) and the workflow snapshot, it computes the **next set of actions**, then applies them in one transaction.

```go
// internal/engine
type Decision struct {
    CreateNodes   []NodeSpawn
    Transitions   []NodeTransition
    EnqueueTasks  []TaskSpec
    Timers        []TimerSpec
    RunTransition *RunTransition
    Events        []Event
}
func Reconcile(snap Snapshot, state RunState, now time.Time) (Decision, error) // PURE FUNCTION
```

- `Reconcile` is a **pure function** (no I/O), so it is easy to test with tables and golden files. Running it any number of times on the same state yields the same result (idempotent).
- The `Applier` layer applies a `Decision` in one transaction: update state, insert tasks, insert outbox events, write audit.

### 9.2 Triggering reconcile

- A queue lives in the `run_wakeups(run_id, due_at)` table. Every run-related change (task finished, approval, signal, timer, API) upserts a wakeup in the same transaction as the change, with `NOTIFY bloomery_wakeup`. An immediate wakeup is due at the database's `now()`, never the server's clock, and a task's lease and heartbeats are set and checked on it too, so a server whose clock is off from Postgres neither holds runs back nor ends leases early or late (ADR 0010: the database is the one clock).
- Engine workers (N goroutines per replica):

```sql
SELECT run_id FROM run_wakeups WHERE due_at <= now()
ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED;
```

  Then, in the same transaction: `pg_try_advisory_xact_lock(hash(run_id))` (if taken: postpone the wakeup by 50 ms and move on) → load state → `Reconcile(now = DB time)` → `Apply` → reschedule the wakeup: delete it if the run finished or nothing is pending, `due_at = now` if the decision changed something, `due_at = WakeAt` for a timer.
- Every other writer (API, lease sweeper, `CompleteTask`) takes the same run lock (blocking) before changing a run, so nothing changes a run while it is reconciled. Details: ADR 0010.
- As built (ADR 0067): a run the engine cannot process is **held**, not failed or retried forever. When `Load` cannot decode the run's state (`ErrCorruptState`; database errors still roll back and retry), or `Reconcile` errors or panics, the engine sets `runs.held_reason`/`held_at` and deletes the wakeup in that transaction, with audit `run.held` and event `dev.bloomery.run.held`. The run keeps its status; writers still record task results, decisions and signals, but the engine drops a held run's wakeups without reconciling it. `RunService.ResumeRun` (`bloomery run resume`, org-admin, idempotent) clears the hold and wakes the run, which reconciles at the current time and is held again if it still cannot be processed. `run cancel` releases a held run so the cancel path, which runs before any node is stepped, can finish it. A run whose state cannot be decoded still shows in the API, without nodes, and other actions on it are refused with a conflict.
- `LISTEN bloomery_wakeup` gives near-instant reaction, plus a 1-second poll loop in case a notify is lost.
- As built: the listener holds its own connection, from `database.directUrl` when set, because a transaction-mode pooler (PgBouncer) does not deliver notifications. It sends itself a probe through the pool at start and the engine refuses to start if the probe never arrives; a listener that stops later is restarted with backoff (1 s to 30 s). Queries may go through a transaction-mode pooler: only transaction-scoped advisory locks are used, and pgx's cached prepared statements need PgBouncer ≥ 1.21 with `max_prepared_statements` > 0 (200 by default in current releases), or `default_query_exec_mode=cache_describe` in the URL (`exec` and `simple_protocol` send jsonb parameters as bytes and fail). An engine that cannot start stops the server with its error. Migrations take a session lock and need a direct connection. Checked with PgBouncer 1.26 in transaction mode: the §29 demo runs through it.
- A timer is just a wakeup with a future `due_at`.

### 9.3 Guarantees

| Guarantee | How |
|---|---|
| No lost steps on crash | All state is in the DB. A wakeup is only deleted in the same transaction as Apply |
| No duplicate execution | Per-run advisory lock + optimistic `version` + unique `(run_id,node_key,visit,item_index)` + `tasks.idempotency_key` |
| Multiple replicas | `SKIP LOCKED` + advisory lock. No leader election needed |
| Tasks never get stuck | Leases expire. A sweeper returns expired tasks to `queued` |
| Runs don't change mid-flight | Immutable snapshot taken at run creation |

### 9.4 Backend interface (contingency)

```go
type ExecutionBackend interface { // pkg/engine
    StartRun(ctx, RunRequest) (RunID, error)
    Signal(ctx, RunID, Signal) error
    Cancel(ctx, RunID, reason string) error
}
```

v0.1 only has the `postgres` backend. This interface exists so a Temporal backend can be added later without changing the public API. Temporal is **not** implemented in v0.1.

---

## 10. Layered policy

### 10.1 Layers (top to bottom)

```
Organization → Unit (repeated down the tree from the root) → Pack → Project → Workflow → Node
```

Each layer has at most one `Policy` (one per scope). Pack, Workflow and Node layers come from the `policy` field of the Pack, the Workflow spec and the node. Packs are layered in the order of the project's `spec.packs`. In explain output and errors, layers are named `org`, `unit/<path>`, `pack/<name>`, `project/<name>`, `workflow/<name>` and `node/<key>`. A Policy may also add layers for runs from one source, under `spec.whenStartedBy.<source>` with `manual`, `schedule`, `issue` or `tracker` (ADR 0041): for such a run they come right after the Workflow layer, in scope order (org, units, project), named `<layer>/startedBy:<source>`, so they bind everything above them except the Node layer; `policy explain --source` shows them. Each policy has two parts:

```yaml
kind: Policy
metadata: {name: center-baseline, scope: unit/dev-center}
spec:
  mandatory:                 # lower layers may only tighten
    agent: {allowedHarnesses: [claude-code, mock], maxTurns: 40}
    sandbox: {minIsolation: container, egressAllow: ["gateway", "git", "registry.internal"]}
    evidence: {required: true}
    budget: {runUsdMax: 50}
  defaults:                  # lower layers may override, but are still clamped by mandatory
    task: {timeoutMinutes: 30}
    verify: {maxFixRounds: 3}
```

### 10.2 Policy field registry

Each policy field is registered with a **merge operator**. Plugins may register additional fields.

| Operator | Meaning for `mandatory` | Example fields |
|---|---|---|
| `ceiling` | Number: take the minimum. A lower layer setting a larger value is a violation | `agent.maxTurns`, `budget.runUsdMax`, `task.timeoutMinutes` |
| `floor` | Number: take the maximum | `approval.minApprovers`, `approval.minReviewSeconds` |
| `subset` | List: take the intersection. A lower layer must be a subset | `agent.allowedHarnesses`, `agent.allowedTools`, `sandbox.egressAllow`, `models.allowed` |
| `superset` | List: take the union | `artifacts.required`, `verify.requiredChecks` |
| `stickyTrue` | Bool: once `true`, lower layers cannot set `false` | `evidence.required`, `verify.required`, `approval.separationOfDuties`, `approval.commentRequired` |
| `ordered` | Ordered enum: take the highest level | `sandbox.minIsolation` (`process` < `container` < `microvm`) |

### 10.3 Algorithm

```
effective = {}
explain   = {}
for layer in layers (top → bottom):
    for field in layer.mandatory:
        if effective.mandatory[field] exists and layer's value is looser per the operator:
            → violation (refused at admission and at run start)
        effective.mandatory[field] = op.combine(old, new); explain[field] = layer
for layer in layers (top → bottom):
    for field in layer.defaults:
        effective.value[field] = layer.defaults[field]; explain[field] = layer
for field in effective.mandatory:
    effective.value[field] = op.clamp(effective.value[field], effective.mandatory[field])
    (clamped values are recorded in explain with a clamped flag)
```

- Admission rejects only the violations raised by the layers the applied resource brings: the Policy's own layer; a Project's pack layers and its project layer; a Workflow's workflow and node layers; a Pack's own layer. Violations that already existed lower down (for example after a higher layer was tightened) do not block unrelated applies; `policy explain` reports them. See ADR 0004.
- Run start refuses the run on any violation, node layers and foreach templates included, because its layers are then frozen: a node blocked on policy could never be unblocked, so there is no `blocked(policy)` state (ADR 0080). Should the engine still meet a violation, it fails the node.
- A mandatory field without any default takes the mandatory value. `clamp` tightens a default to the mandatory constraint (minimum for `ceiling`, intersection for `subset`, and so on) and sets the `clamped` flag.
- The result `EffectivePolicy{Values, Mandatory, Explain, Violations}` is computed at **run creation** (layers down to Workflow only) and at **task creation** (adding the Node layer). It is stored in the snapshot and the JobSpec.
- `bloomery policy explain --project X --workflow Y --node Z` prints each field with its value and source layer. For a `foreach` that is the node's own policy, not the one in its `template`, which applies to the items alone.
- Complex policy conditions (e.g. "only allow Bash when the project has label X") are written in CEL under `spec.rules[]` and evaluated at admission or task creation.

### 10.4 Policy fields in v0.1

`agent.allowedHarnesses`, `agent.allowedTools`, `agent.maxTurns`, `models.allowed`, `task.timeoutMinutes`, `verify.required`, `verify.maxFixRounds`, `verify.requiredChecks`, `verify.afterIntegrate` (stickyTrue; ADR 0045), `verify.freshSandbox` (stickyTrue; ADR 0051), `verify.protectedPaths` (superset), `verify.onProtectedChange` (ordered `review` < `fail`; unset means `fail`), `verify.protectedReviewRoles` (superset; ADR 0040), `scan.onBaseSecret` (ordered `off` < `warn` < `fail`; unset means `warn`; ADR 0054), `budget.runUsdMax`, `budget.nodeUsdMax`, `approval.requiredForNodeTypes`, `approval.minApprovers`, `approval.separationOfDuties`, `approval.minReviewSeconds` (floor; ADR 0059), `approval.commentRequired` (stickyTrue; ADR 0059), `sandbox.minIsolation`, `sandbox.egressAllow`, `evidence.required`, `artifacts.required`, `mcp.allowedServers`, `skills.allowed`, `skills.required`, `skills.maxRiskTier`, `skills.maxActive` (default 20), `knowledge.allowedSources` (subset), `knowledge.maxClassification` (ordered, `public` the strictest: a lower layer may only lower it), `knowledge.requirePinned` (stickyTrue: no on-demand search), `knowledge.required` (superset; ADR 0052), `runner.allowedPools` (subset), `runner.requiredLabels` (superset; ADR 0042).

---

## 11. Identity, authorization, approval

### 11.1 Identity

- Users sign in with **OIDC** (required in production). The dev profile has static users and tokens.
- Personal API tokens and service account tokens are both scoped and expiring.
- **v0.1 (ADR 0011):** a users file holds static users with bearer tokens (`Authorization: Bearer`); `bloomery dev` generates one with random tokens in `.bloomery/users.yaml`. Users marked `org-admin` there bootstrap an empty installation. `bloomery server` refuses to start unless a users file is set or authentication is explicitly disabled.
- **As built (M8, ADR 0021):** besides users-file tokens, the server accepts personal API tokens (`blp_…`, `AuthService.CreateAPIToken|ListAPITokens|RevokeAPIToken`, 30 days by default, at most 365) and browser sessions (`bloomery_session` cookie, server-side, 12h by default). OIDC sign-in uses the authorization code flow with PKCE and a nonce under `/auth/login` and `/auth/callback`; the user id is the `usernameClaim` (default `preferred_username`). A cookie only authenticates a POST with a Connect/JSON/proto content type and a matching `Origin` (CSRF). `auth.tokenLogin` (on in `bloomery dev`) lets a browser sign in with a pasted token. `AuthService.WhoAmI` returns the user, sign-in method and whether they are org-admin.
- **Groups (ADR 0043):** with `auth.oidc.groupsClaim` set, each OIDC sign-in reads the user's groups (ID token, else userinfo) into `user_groups`, replacing that user's earlier ones, with an audit entry and `dev.bloomery.user.groups.synced` when they change. A membership counts for `auth.oidc.groupsMaxAge` (default 24h) after the sign-in that saw it, whatever credential the user then presents (session, API token, a scheduled run, a chat approval). `WhoAmI` returns them.
- **SCIM provisioning (ADR 0048):** with `auth.scim` set, the identity provider manages users and groups through SCIM 2.0 under `/scim/v2/` (`Users`, `Groups`, `ServiceProviderConfig`; filters `eq` joined by `and`; PATCH as Entra ID and Okta send it), authenticated by its own bearer token from `auth.scim.tokenEnv` (default `BLOOMERY_SCIM_TOKEN`, through the secret store) and by nothing else. A SCIM user's lowercased `userName` is the Bloomery user id, so it must equal the OIDC `usernameClaim`; a group's `displayName` is what `group:<name>` matches. Memberships go to `user_groups` with source `scim` and no expiry, in the same transaction as the SCIM change. Deactivating (`active: false`) or deleting a user, in that transaction, revokes all their API tokens and sessions and removes their memberships from every source; `RBAC.Authorize` then denies them every action whatever the credential (users-file token, scheduled run, chat or SCM approval), and OIDC or token sign-in is refused. A deleted user stays as a tombstone so stays blocked; reactivating restores their SCIM groups. Every change is audited with actor `scim` and emits `dev.bloomery.scim.user.*` / `dev.bloomery.scim.group.*` and `dev.bloomery.user.revoked`.
- Runners use a **runner-specific credential**, obtained with a single-use join token. The credential is bound to the runner's Ed25519 public key.
- **SCM identity links (ADR 0029):** a user links one login per SCM provider by proving control of both: `IdentityService.CreateLinkCode` (CLI `bloomery identity link github --login L`) returns a one-time code bound to the user, provider and login (15 minutes, only its sha256 stored), and the person comments `/bloomery link <code>` as that login on an issue of a connected repository. The verified webhook's sender must be that login. A login belongs to at most one user. `ListLinks` shows your links (everyone's for an org-admin with `all`); `Unlink` removes yours, and an org-admin may remove anyone's but never create one. Linking and unlinking are audited (`identity.link`, `identity.unlink`) and evented.

### 11.2 Authorization: two layers

1. **System permissions (scoped RBAC):**
   - `org-admin`, `unit-admin` (administer a subtree: users, runner pools, templates, policy, audit)
   - `project-owner`, `project-member`, `viewer`
2. **Per-project job roles** (BA, SA, Dev, QA…, defined by the pack or project): decide who may **run** (`runBy`) and **approve** (`approvers.role`) which nodes.

Rules:
- Admins can see everything in their scope but **may not run or approve nodes** without the matching job role.
- **Where bindings live (v0.1):** `Organization.spec.admins`, `Unit.spec.admins` (covers the subtree), `Project.spec.owners/members/viewers`; anyone in `Project.spec.jobRoles` counts as a member. Each entry is a user id or `group:<name>`, matching every user currently in that identity provider group by its exact name (ADR 0043); Skill and McpServer `owners` accept it too. Chat mentions for an approval reach the group members Bloomery has seen sign in.
- **Default rules:** authenticated users may read configuration. Applying needs an admin role over the scope, or project-owner for project-scoped resources (a Project itself is managed by its unit's admins). Starting runs, sending signals and deciding approvals need project membership. Cancelling needs an admin role, project-owner, or being the run's trigger.
- The authz engine is a function `Authorize(subject, action, resource) (bool, reason)`. The default implementation is in code. The interface allows swapping in OpenFGA or Cedar via plugin (v0.2).

### 11.3 Approvals and the Inbox

- A `human` node creates an **inbox** item for everyone with a matching role.
- A person decides only once per node. Reaching `count` approvals gives `succeeded`. A single rejection gives `rejected`.
- On rejection: if `onReject.goto` is set, a new visit of the target node is created with `feedback` = the comments. The engine **automatically generates a `retro-<node>.md` artifact** from the comments (no LLM call). Exceeding `maxRejects` fails the run.
- `separationOfDuties: true` means whoever triggered the run or ran the previous node may not approve.
- Reviewer attention (ADR 0059): a visit records when it started waiting for approval (`waiting_since`, set by the engine). Policy `approval.minReviewSeconds` refuses an approval until that many seconds later, and `approval.commentRequired` refuses one without a comment, on every path that records a decision (API and Inbox, forms, chat, protected-change reviews), as `POLICY_VIOLATION` saying which field and, for time, how many seconds are left. Rejections are never held back. Nothing is recorded for a refused attempt.
- The inbox gathers four kinds of items: approvals, input (forms), manual signals, budget unblocks.
- An approval, form or protected-change item carries what the decision is about: the run's newest artifact at each node, foreach item and path, newest first, at most 20 (`InboxItem.artifacts`; `ListArtifacts` has them all). The UI renders Markdown artifacts in the item as untrusted input: raw HTML is not rendered, `javascript:` and other unsafe link targets are dropped, images are never loaded (a remote image would carry data out in its URL), and links open without a referrer. `bloomery inbox list` lists them and `bloomery run artifact <run> <id>` prints one.

---

## 12. Runner and execution protocol

### 12.1 Registration

1. An org-admin creates a join token (`AdminService.CreateJoinToken`, CLI `bloomery runner-token create`): single-use, valid 1 hour by default and at most 7 days. The server stores only its sha256. It names the pool its runner joins (`--pool`): `default`, or a `RunnerPool` that exists (ADR 0042). The runner cannot choose or change its pool.
2. The runner generates an Ed25519 key pair and stores the private key **outside every directory mounted into a sandbox**, with file mode 0600.
3. The runner calls `Register(joinToken, name, publicKey, labels, capabilities)` and receives a runner credential (`blr_…`, shown once, stored as sha256). Every other `RunnerService` call sends it as `Authorization: Bearer`; user tokens are not accepted there. `RevokeRunner` invalidates it.
4. **Capabilities** include: available harnesses (and versions), sandbox providers with isolation levels, CPU architecture, free-form labels (`java`, `maven`, `gpu`…). The runner declares its labels itself, so they pick capabilities and are never a security boundary; the pool is the boundary.

### 12.2 Lease (long-poll, outbound-only from the runner)

```
LeaseTask(waitSeconds)                 ──(waits up to 30s)──▶ {taskId, leaseId, JobSpec, digest, credentials} | empty
Heartbeat(taskId, leaseId, progress)   every 10s, extends the lease by 60s
StreamLogs(taskId, leaseId, chunks)    batched chunks {seq, stream, data}
UploadArtifact(taskId, leaseId, path, sha256, bytes)
CompleteTask(taskId, leaseId, digest, result, attestation, idempotencyKey)
```

- The server picks tasks with `FOR UPDATE SKIP LOCKED`, requiring that the runner's capabilities satisfy `task.requirements` (harness, `minIsolation`, every label in `tasks.req_labels`) and that the runner belongs to the task's pool (`tasks.pool`). **As built (ADR 0042):** a task of an agent or script node runs in the node's `runsOn.pool`, else `Project.spec.runsOn.pool`, else `default`; a foreach's integrate task uses the foreach node's. Its required labels are the union of the project's and the node's `runsOn.labels` and policy `runner.requiredLabels`; a pool outside policy `runner.allowedPools` fails the node with `runner_pool_not_allowed`. When a run starts, every pool its tasks would use must exist (or be `default`) and let the project use it: a `RunnerPool` at org or at a unit above the project, listing it in `allowedProjects` when that is set (a `RunnerPool` named `default` narrows the default pool). Action tasks stay on the server. A node whose task waits for a runner shows the pool and labels (`NodeInstance.queued_on`). It then takes the run lock **without waiting**; a run busy in a reconcile is skipped this round, so leasing never deadlocks with the engine (ADR 0010).
- Every lease gets a fresh `leaseId`. `Heartbeat`, `StreamLogs`, `UploadArtifact` and `CompleteTask` must present it. When the lease is gone (expired and handed to another runner, task canceled) they fail with `FAILED_PRECONDITION` and the runner stops.
- The JobSpec is sent as RFC 8785 canonical JSON, so the runner can check the digest. Short-lived credentials (the SCM token) are issued after the lease commits and are not part of the digest; an SCM token that can be revoked is revoked when its lease ends (ADR 0070, §18.2).
- On `CompleteTask` the server re-checks everything: the task is held by this runner under this `leaseId`, the lease is live, the digest matches the JobSpec, every artifact named in the result was uploaded with the stated sha256 and size. A retry with the same `leaseId` and idempotency key returns the recorded status.
- v0.1 limits: `StreamLogs` is unary (one batch per call) and a task's log is capped at 4 MiB; `UploadArtifact` takes at most 8 MiB inline. Presigned uploads and log streaming are planned.
- `action` tasks (`scm.openMergeRequest`, `scm.comment`, …) are never leased to runners. The server's action worker leases them itself, with the same lease and completion rules, and runs the action plugin with the server's SCM credentials (ADR 0012).

### 12.3 JobSpec

```json
{
  "taskId": "…", "runId": "…", "nodeKey": "build", "visit": 1, "itemIndex": 0, "attempt": 1,
  "kind": "agent|script|integrate",
  "repo": {"provider": "gitlab", "url": "…", "baseRef": "run/2417", "pushRef": "run/2417/build-0"},
  "credentials": {"scm": {"token": "<short-lived, scoped to 1 repo, push only to prefix run/2417>", "user": "oauth2", "expiresAt": "…"}},
  "sandbox": {"template": "java-17@sha256:…", "minIsolation": "container",
              "egressAllow": ["gateway.internal:443", "gitlab.internal:443"]},
  "dataPlan": {"mode": "seed", "ref": "…"},
  "runner": {"pool": "eu-private", "labels": ["gpu"]},
  "knowledge": {"queries": [{"query": "refund rules", "sources": ["payments-docs"], "k": 8}],
                "search": {"sources": ["payments-docs"], "maxCalls": 20}},
  "lessons": {"max": 3, "appliesTo": ["project", "unit"]},
  "agent": {"harness": "claude-code", "model": "…", "maxTurns": 40,
            "allowedTools": ["Read", "Edit", "Bash(mvn *)"],
            "skills": [{"name": "api-standard", "digest": "sha256:…", "source": "git+https://…@<commit>//skills/api-standard"}],
            "mcpServers": [{"name": "jira", "transport": "http", "url": "…", "toolPins": {…}, "digest": "sha256:…"}],
            "prompt": "…"},
  "gateway": {"baseUrl": "https://gateway.internal", "virtualKey": "<per task, capped>"},
  "budget": {"remainingUsd": 3.2},
  "verify": {"enabled": true, "maxFixRounds": 3, "checks": ["build", "test", "contract"],
             "commands": {"build": "mvn -q package", "test": "mvn -q test"},
             "contract": {"requiredArtifacts": ["docs/design.md"]}},
  "timeouts": {"taskMinutes": 30},
  "evidence": {"required": true}
}
```

`jobspec_digest = sha256(JCS(JobSpec without credentials))`, with JSON canonicalized per RFC 8785. This digest goes into the attestation. The reconciler builds the JobSpec from the run snapshot; the task id is assigned before the digest is computed, so the digest covers it (ADR 0012).

### 12.4 Execution pipeline on the runner

```
1. Prepare the sandbox from the template (SandboxProvider.Create)
2. Workspace: git clone --reference <cache> → checkout baseRef → create pushRef
3. Load context: the repo's AGENTS.md (the harness makes sure the agent reads it, ADR 0055), skills (unpacked where the harness reads them), MCP config, knowledge passages (`.bloomery/knowledge.md`, ADR 0026)
4. Prepare data (DataProvider.Provision) if any
5. Run the harness (agent) or the command (script) INSIDE the sandbox
6. If verify: run the verification loop (section 17)
7. Check the artifact contract
7a. Destroy the agent's sandbox, then put the work tree back to the tree the checks ran on and run the secret scan and the protected-path check on it (ADR 0077)
8. Commit (author: service identity, trailer `Bloomery-Task: <id>`) → push pushRef
9. Collect artifacts, compute sha256, upload
10. Build the TaskStatement → sign with the runner key (OUTSIDE the sandbox) → CompleteTask
11. Destroy the sandbox and data (always runs, even on error)
```

- The workspace's git directory is a sibling of the work tree and is **not mounted** into the sandbox. Host git runs with hooks, fsmonitor and user/system config disabled, so nothing the agent writes is executed outside the sandbox. `.bloomery/outputs.json`, `.bloomery/knowledge.md` and `.bloomery/lessons.json` are never committed, whatever the repository's `.gitignore` says: the runner stages what git would add, then takes them back out (ADR 0078). The rest of the work tree is committed unless `.gitignore` excludes it, and the agent's system prompt says so.
- Before step 1 the runner checks the push branch tip: if it already carries `Bloomery-Task: <this task>` (a previous lease pushed and died before `CompleteTask`), the runner skips the work and completes with that commit (`reusedCommit: true`); outputs travel in a `Bloomery-Outputs` trailer when small. The push is never forced, so a branch moved by someone else fails the task instead of being overwritten.
- When the lease is lost (heartbeat answers `FAILED_PRECONDITION`) the runner cancels the work and does not complete. When the runner stops, it abandons the task and the lease expires.

---

## 13. Sandbox

### 13.1 Interface

```go
// pkg/plugin/sandbox
type Provider interface {
    Info() ProviderInfo // name, isolation level, features (snapshot, pause, egressControl)
    Create(ctx context.Context, spec Spec) (Sandbox, error)
}
type Sandbox interface {
    ID() string
    Exec(ctx context.Context, cmd ExecRequest) (ExecResult, error) // stream stdout/stderr
    PutFiles(ctx context.Context, files []File) error
    GetFiles(ctx context.Context, paths []string) ([]File, error)
    Snapshot(ctx context.Context) (SnapshotRef, error)   // optional, advertised via features
    Pause(ctx context.Context) error                      // optional
    Resume(ctx context.Context) error                     // optional
    Destroy(ctx context.Context) error
}
type Spec struct {
    Template     TemplateRef
    CPU, MemoryMB, DiskMB int
    Egress       EgressPolicy   // host:port allowlist. Empty = block everything
    Env          map[string]string
    Mounts       []Mount        // the workspace, check rules and caches; ReadOnly is enforced or Create fails
    Workdir      string         // where commands start; usually the workspace mount target
    Timeout      time.Duration
}
```

### 13.2 Isolation levels and providers

| Provider | Level | v0.1 | Notes |
|---|---|---|---|
| `process` | `process` | ✅ | Dev/test only. Temp directory, clean env, rlimits. Refuses read-only mounts it cannot enforce. Attestation explicitly records `isolation: process` (low assurance) |
| `docker` | `container` | ✅ | Dedicated `--network` routed through the egress proxy, `--read-only` rootfs, non-root user, cap-drop ALL, default seccomp |
| `kata` | `microvm` | v0.2 | Kata Containers (Firecracker/Cloud Hypervisor) via containerd or K8s RuntimeClass |
| `e2b`, `opensandbox` | `microvm` | community | Via external plugins |

The `docker` provider (ADR 0015) drives the `docker` CLI, or `podman` with the same flags: one container per sandbox (`--init`, `tail -f /dev/null`), tmpfs `/tmp` and `HOME`, `no-new-privileges`, pids/memory/cpu limits, `--network none` unless the egress proxy provides a network, uid:gid of the runner by default (65532 for a root runner). Environment values go through a 0600 `--env-file`, never the command line. Files are written and read from inside the container. A timeout or cancel kills the command's whole process group inside the container.

At `container` and above, `Destroy` stops every process the sandbox's commands started, detached ones included, before it returns; the conformance suite checks it (ADR 0077). The runner relies on it: it destroys the agent's sandbox before it checks and commits the work tree, so nothing the agent left running in the background can change the commit after the checks. The `process` provider cannot promise this and is not a boundary.

### 13.3 Egress

- Each sandbox only sees an **egress proxy** controlled by the runner (an HTTP CONNECT proxy with a host:port allowlist taken from the JobSpec). All other connections are blocked at the network layer (internal Docker network + proxy container).
- Special names in the allowlist: `gateway` (model gateway), `git` (the project's SCM), `registry` (internal package registry). The runner resolves these names to real hosts.
- As built (ADR 0016): the docker sandbox gives each sandbox its own `--internal` network and one sidecar container, alias `egress`, running `bloomery egress-proxy --allow …` (a linux build of bloomery, mounted read-only). The sidecar also joins the shared outbound network `bloomery-egress`; the sandbox gets `HTTP(S)_PROXY=http://egress:3128`. The proxy forwards CONNECT and plain-HTTP requests to listed `host[:port]` (default port 443, `*.domain` wildcards) and answers 403 otherwise. Special names come from the runner's `egressNames`; `git` defaults to the repository's host; a name with no address is left out (fail closed). Destroy removes the sidecar and the network.

### 13.4 Templates and speed

- A `SandboxTemplate` declares the image and preparation steps (installing dependencies). The runner builds and caches by digest.
- As built (ADR 0017): providers that implement the optional `sandbox.TemplateBuilder` bake the steps into an image (one `RUN` per step, tagged `localhost/bloomery-template:<sha256 of image and steps>`, reused while the tag exists), so setup runs once, at build time, without the workspace. Other providers (process) run the steps in every sandbox, in the workspace. Setup steps must therefore not depend on repository files. An image no task used for the runner's `cacheRetention` is removed through `TemplateBuilder.RemoveTemplate` and built again on the next use; repository mirrors under `cacheDir` follow the same rule (ADR 0081).
- Caches shared between tasks: git objects (reference repo, read-only), dependency caches (Maven/npm) mounted read-only; each task gets its own writable layer.

---

## 14. Sandbox data (DataProvider)

```go
// pkg/plugin/data
type Provider interface {
    Info() Info
    Provision(ctx context.Context, plan Plan, sb sandbox.Sandbox) (Handle, error) // returns connection info
    Release(ctx context.Context, sb sandbox.Sandbox, h Handle) error
}
```

| Mode | v0.1 | Description |
|---|---|---|
| `none` | ✅ | No data |
| `seed` | ✅ | Runs a DB container on the sandbox network, loads fixtures (SQL or dump). Dies with the sandbox |
| `branch` | v0.2 | Copy-on-write branch from a golden snapshot (Postgres: Neon/Xata/overlay plugin) |
| `sharedReadOnly` | v0.2 | Connects to a shared replica with a read-only account; the host is added to egress |

As built (ADR 0018): `seed` needs a sandbox implementing the optional `sandbox.Attacher` (docker). Every docker sandbox has its own `--internal` network; the database runs on it as host `db`, with fixtures (workspace paths) mounted read-only into `/docker-entrypoint-initdb.d/NN-<name>` in order, and `Provision` returns once the port listens. Port and password are guessed for postgres, mysql, mariadb, mongo and redis images (`seed.port`, `seed.env` override). Every command in the sandbox gets `BLOOMERY_DATA_HOST`, `BLOOMERY_DATA_PORT`, the seed env and, for postgres, `PG*` variables. A runner without the mode, or a sandbox that cannot attach, fails the task (`unsupported`, `data_failed`).

Rule: **production data never enters a sandbox**. Golden snapshots must go through a data-masking pipeline (outside Bloomery's scope; Bloomery only references masked snapshots).

---

## 15. Agent harness

### 15.1 Interface

```go
// pkg/plugin/harness
type Harness interface {
    Info() HarnessInfo // name, version, supportsResume, supportsMCP, supportsSkills
    Prepare(ctx context.Context, sb sandbox.Sandbox, cfg Config) error // writes config, skills, MCP into the sandbox
    Run(ctx context.Context, sb sandbox.Sandbox, req RunRequest) (RunResult, error)
    Resume(ctx context.Context, sb sandbox.Sandbox, sessionID string, req RunRequest) (RunResult, error) // req.Prompt is the next message
}
type RunResult struct {
    ExitCode     int
    SessionID    string
    Usage        Usage   // inputTokens, outputTokens, costUsd (self-reported by the harness)
    Outputs      map[string]any // read from .bloomery/outputs.json if the agent wrote it
    TranscriptRef string
    BudgetExceeded bool // the gateway refused a call with the task's budget spent (ADR 0073)
}
```

### 15.2 Reference harnesses

- **`mock`:** deterministic, reads a script from configuration (a list of file changes per run, fake cost). Required so e2e tests run without network.
- **`claude-code`:** invokes the CLI in non-interactive mode with JSON output. Parameters come from the JobSpec: max turns, allowed tools, model, gateway base URL and virtual key via environment variables. Resumes by session id. Reads `session_id` and cost from the JSON output. As built (ADR 0014): `claude -p --output-format json --permission-mode dontAsk --strict-mcp-config` with the prompt on stdin; `CLAUDE_CONFIG_DIR` points into the harness state directory `.bloomery/harness/` (never committed), so skills go to its `skills/` and session transcripts stay there for resume; MCP servers go to `.bloomery/harness/mcp.json` (`--mcp-config`), and the repository's own MCP config is ignored. The gateway key is kept in memory and passed as `ANTHROPIC_API_KEY`, never written to the workspace. Claude Code v2.1.281 and later read the repository's `AGENTS.md` themselves when it has no `CLAUDE.md`, `.claude/CLAUDE.md` or `CLAUDE.local.md`; for an older CLI (`--version`, probed in `Prepare` only when that is the case) the harness writes an `@AGENTS.md` import into the user-level `CLAUDE.md` of its `CLAUDE_CONFIG_DIR`, so the repository is untouched (ADR 0055).
  - Note for implementers: re-verify flag names and output structure against the CLI version in use, and write tests against a fake CLI with the same interface.
- **`cli`** (ADR 0030): any agent CLI with a headless mode, described by a profile in `harnessConfig` instead of code. A profile gives `command`, argument groups `args` and `resumeArgs` (a group that uses an empty variable is left out), `env`, `skillsDir`, `mcp {file, format: mcpServers|codex|opencode}` and `files` (fixed settings files, no variables, ADR 0072) under the state directory, and `output {format: json|jsonl|text, sessionID, inputTokens, outputTokens, costUSD, failure}` as dotted paths. Variables: `${model}`, `${maxTurns}`, `${allowedTools}`, `${systemPrompt}`, `${prompt}`, `${session}`, `${gatewayURL}`, `${gatewayKey}` (env only), `${stateDir}`, `${mcpConfig}`, `${skillsDir}`; path variables in `env` become absolute inside the sandbox. The prompt goes on stdin unless a group uses `${prompt}`; the system prompt goes before the prompt unless a group uses `${systemPrompt}`. `Prepare` refuses a JobSpec with allowed tools, skills or MCP servers the profile cannot pass; `maxTurns` it cannot pass is reported and left to the budget. The runner's `harnessPlugins` lets several names share it (`codex: cli`), and policy and evidence see those names. Profiles for Codex, Gemini CLI, OpenCode and Aider are in `examples/harnesses/`, each checked against a pinned CLI version (ADR 0072). Whether the agent reads `AGENTS.md` is up to its CLI: Codex and OpenCode do, Gemini CLI does through `context.fileName` in the settings file its profile writes, Aider needs `--read AGENTS.md` (ADR 0055).
- **`codex`** and **`opencode`** (ADR 0074): the Codex CLI and OpenCode with what a profile cannot express, checked against the versions in `examples/real-run/Containerfile.cli`. Both write their configuration under the state directory before every run (Codex: `CODEX_HOME`; OpenCode: inline `OPENCODE_CONFIG_CONTENT` plus `XDG_*`), point it at the gateway as a custom provider that reads the key from `BLOOMERY_GATEWAY_KEY` in the environment, resume by session id, unpack skills and pass MCP servers, and read `AGENTS.md` themselves. `allowedTools` (Claude Code names) are enforced or refused in `Prepare`: `codex` installs a PreToolUse hook that blocks every Codex tool not mapped from them (and restricts MCP servers with `enabled_tools`) and refuses patterns such as `Bash(mvn *)`; `opencode` writes `permission` rules (deny all, each known permission explicitly, `Bash(p)` as a command pattern, MCP as `<server>_<tool>`) and refuses patterns on other tools. `codex` passes `outputsSchema` as `--output-schema` and returns the final answer as `RunResult.Outputs` (`ignoreOutputsSchema` to turn off); with `opencode` the agent writes `.bloomery/outputs.json`. Gateway models are described in `harnessConfig.<name>.models` (`contextWindow`, `maxOutputTokens`, `pricing` in USD per 1M tokens, `reasoningEffort` for Codex): Codex gets the context window and compacts at 90% of it and the harness computes the cost; OpenCode gets limits and prices and reports the cost. `maxTurns` is OpenCode's step limit; Codex has none (logged). The `cli` profiles stay the generic path.

### 15.3 Structured output

The agent is instructed (via a system prompt added by Bloomery) to write `.bloomery/outputs.json` when the workflow needs outputs, e.g. `openQuestions`. If the node declares `outputsSchema`, the runner adds the schema to that system prompt, for every harness, and also passes it as `harness.Config.OutputsSchema`: a harness whose CLI can hold the agent's final answer to a JSON Schema returns that answer as `RunResult.Outputs`, which the runner takes instead of the file. Whatever their source (agent file, harness answer, or a script's file), the runner validates the outputs before it commits anything; a mismatch, or a missing file when the schema requires a field, fails the task with `outputs_invalid`. Admission refuses an `outputsSchema`, a `form`, an input's `items` or a pack artifact type's `jsonSchema` that does not compile. Schemas are compiled in one place, `pkg/schema`, which refuses a `$ref` outside the schema itself, so a schema cannot read files or URLs.

---

## 16. Model gateway and budget

### 16.1 Gateway

```go
// pkg/plugin/gateway
type Gateway interface {
    Info() Info                                                 // name, authoritativeUsage, usageDelay
    IssueKey(ctx context.Context, req KeyRequest) (Key, error)  // per task: maxBudgetUsd, allowedModels, ttl; Key.Providers
    Usage(ctx context.Context, keyID string) (Usage, error)     // a revoked key's too
    RevokeKey(ctx context.Context, keyID string) error
}
```

- `passthrough` (v0.1): no real gateway. The runner uses a preconfigured provider key: `providerKey: {env, baseURL}` in runner.yaml names the environment variable holding it and, optionally, the endpoint (the egress name `gateway` then resolves to its host). The key a server-side gateway issues always wins. Cost comes from the harness. Dev only.
- `litellm` (v0.1): uses LiteLLM's admin API to create virtual keys with a budget ceiling and model list. Usage from the gateway is the **authoritative cost source**.
- As built (M6): the server issues the key when a runner leases an agent task, never in the JobSpec: it travels in the lease's `Credentials` (`gatewayUrl`, `gatewayKey`), outside the signed digest. The cap is the JobSpec's `budget.maxUsd` and the model list the agent's model. The task stores only the key's id (`tasks.gateway_key_id`, LiteLLM's hashed token); a new lease revokes the previous lease's key. At `CompleteTask`, when `Info().AuthoritativeUsage` is true, the key's spend replaces the harness's cost (both are kept in the task result) and the key is revoked afterwards. The runner gives the URL and key to the harness and resolves the egress name `gateway` to the URL's host when `egressNames` does not name it. The LiteLLM master key comes from an environment variable (`masterKeyEnv`, default `LITELLM_MASTER_KEY`).
- As built (ADR 0049): a key for one model names the providers the gateway routes it to (`Key.Providers`, sorted; LiteLLM reads them from `GET /model_group/info`, passthrough reports none). The lease carries them (`Lease.model_providers`) and the runner signs them into the task attestation as `modelProviders`. A failed lookup fails the key issue, so the lease is retried rather than attested without them.
- As built (ADR 0066): gateways that record spend in batches report it late, so a key's usage read at completion can miss the last calls (LiteLLM writes spend every `proxy_batch_write_at`, 10 s by default, plus jitter). `Info().UsageDelay` says how late; when it is above zero, completion records the figure as provisional (`tasks.usage_settles_at` = completion + delay). A settler on every replica (every 15 s, claims with `FOR UPDATE SKIP LOCKED`) reads `Usage` again once due, sets the task's cost, rolls the difference up into node, run and parents, wakes the run, and writes audit `task.usage_settled` and event `dev.bloomery.task.usage_settled` (`provisionalUsd`, `settledUsd`) in one transaction. A failed read is retried a delay later; after 24 hours the task keeps its provisional cost (`task.usage_unsettled`). `Usage` works on revoked keys (`ErrUnknownKey` only for a key never issued), so keys are still revoked at completion. LiteLLM sums the key's spend logs (`GET /spend/logs?api_key=`), because `/key/info` freezes a deleted key's spend at deletion; `usageDelay` in its config defaults to 2m, above LiteLLM's own 90-second bound on a spend write.
- As built (ADR 0068): a key lives only while its lease does. Each issued key is recorded in `gateway_keys` (id, task, lease, expiry, `revoked_at`) in the transaction that sets `tasks.gateway_key_id`. Besides the revocation at `CompleteTask` and on a new lease, the same upkeep loop as the settler revokes every unexpired key whose task no longer holds its lease (requeued after expiry, cancelled, failed as `lost`, or leased again), 64 per step, retrying failures; `ErrUnknownKey` counts as revoked. A runner that lost its lease therefore cannot keep spending until the key's TTL. Their spend is charged by ADR 0069.
- As built (ADR 0069): every lease's spend is charged, and settling works per key. `gateway_keys` has `charged_usd`, `ended_at` and `settles_at`; `tasks.usage_settles_at` is gone. `CompleteTask` adds its lease's cost to the task (no longer replaces it) and records it as the key's `charged_usd`, with `settles_at` = completion + `UsageDelay`; a key revoked because its lease ended otherwise gets `settles_at` = revocation + `UsageDelay`. The settler claims due keys, reads `Usage`, adds `spend − charged_usd` to the task and rolls it up to node, run and parents, wakes the run, and records `task.usage_settled` (with `leaseId`); only the completing lease's figure replaces `result.gatewayUsage`. Without `AuthoritativeUsage` keys are not charged. When a task with earlier keys is leased again under a capped budget, the new key's cap is `maxUsd` minus what those keys spent (read now, at least `charged_usd`); a failed read fails the lease, and with nothing left the task fails with `budget_exceeded` (audit `task.budget_spent`) instead of getting a key.

### 16.2 Budget

- Ceilings at two levels: run (`budget.runUsdMax`) and node (`budget.nodeUsdMax`). A project may set values below the ceiling.
- Before enqueuing a task: `remaining = min(nodeCap − nodeCost, runCap − runCost)`. If `remaining ≤ 0`, the node goes to `blocked(budget)` and emits a `budget.exceeded` event.
- The task's virtual key is created with `maxBudgetUsd = remaining`, so the **gateway enforces a hard stop** even if the agent overruns.
- After each task: add the cost (gateway figures preferred) to the node, then roll up to the run and parent run; a late gateway figure settles the difference (ADR 0066).
- Unblocking: a project owner raises the node or run budget, still ≤ the `mandatory` ceiling. This is recorded in audit and the inbox. The node returns to `ready`.
- As built (M6): `nodeCost` sums every visit of the node key, so a node sent back by a gate or a rejection keeps its spending; `runCost` includes child runs. Only agent tasks are budgeted; the remaining amount goes into the JobSpec as `budget.maxUsd` and caps the gateway key. A blocked node has status `blocked` with error code `budget_exceeded`, keeps the run `running`, and appears in the project owners' inbox (`kind: budget`). `InboxService.RaiseBudget` (`bloomery inbox raise-budget RUN --usd N [--node KEY]`) sets `node_instances.budget_usd` or `runs.budget_usd`, which replaces the policy value for later visits too. A value above the `mandatory` ceiling (run layers plus the node's own layer) is **refused, not clamped** (§10), as is one that leaves nothing to spend; repeating the same value is a no-op. The raise is audited (`run.budget.raise`), emits `dev.bloomery.budget.raised`, and returns blocked nodes to `ready`; the reconciler blocks them again if another ceiling is still exhausted.
- As built (ADR 0073): a task the gateway stops mid-way also blocks its node instead of failing the run. Agent CLIs exit with an error when the gateway refuses a spent key (Claude Code 2.1 prints LiteLLM's `budget_exceeded` error as its result and exits 1); the harness reports `RunResult.BudgetExceeded` (`harness.BudgetRefusal` recognises the refusal; `claude-code` reads it from the CLI's result, `codex` from the failed turn, `opencode` from its error events, and `cli` from the events its profile marks as failures and the tail of the CLI's stderr, `harnesskit.Stderr`; Aider shows no sign of it), and the runner fails the task with code `budget_exceeded`. When an agent task fails with that code, or fails with a ceiling already reached by the recorded spend, and a ceiling applies, the node goes to `blocked(budget)` with `budget.exceeded` (`gatewayRefused: true` for a refusal). The refusal counts even when the recorded spend is still below the ceiling, since gateway usage settles after the task (ADR 0066). After a raise the node gets a new task: attempt = the latest attempt + 1, idempotency key `<run>/<node>/<attempt>`. The new attempt starts from the run branch; the failed attempt pushed nothing.

---

## 17. Verification

### 17.1 Self-fix loop on the runner

```
agent.Run(prompt)
round = 0
loop:
    results = run checks in order [build, test, contract, ...requiredChecks]
    if all pass: break
    if round == maxFixRounds or budget exhausted: fail (keep the report)
    agent.Resume(session, "Verification failed:\n" + error summary (truncated, max N KB))
    round++
→ verify-report.json {checks:[{name, status, durationMs, logRef}], fixRounds, result}
```

- Checks run **inside the sandbox but are driven by the runner**: the agent does not choose the commands; they come from the JobSpec.
- **Preventing agents from editing tests and check rules:** the JobSpec's `verify.protectedPaths` (globs) is the union of `Project.spec.verify.protectedPaths` and policy `verify.protectedPaths`, so an organization or unit can protect lint configs and architecture tests in every project. The runner lists the workspace's changes with git outside the sandbox, leaving out the files it never commits (the harness state directory `.bloomery/harness/`, `.bloomery/outputs.json`, `knowledge.md`, `lessons.json`), so a glob like `**/*.md` does not hit the instructions file a harness writes for itself. Under `verify.onProtectedChange: fail` (the default) a hit after any agent round fails the task with `protected_path_modified`. **As built (ADR 0040):** under `review`, with `verify.protectedReviewRoles` set, the rounds go on; the hits in the final change are committed and pushed, reported in `TaskResult.protected_changes` and the attestation (`protectedPathsCheck: review`, `protectedChanges`), and their diff is uploaded as artifact `protected-changes`. The server checks them against the leased JobSpec and stores them with the roles from that JobSpec. The node then waits in `waiting_approval` until a holder of each role approves (each approval records the role it counts for, `approvals.role`); the person who started the run and the one the node ran for may not decide. Approval adds `outputs.protectedReview: {files, approvedBy}`; a rejection fails the node with `protected_change_rejected`. `review` without a role fails closed. Script and integrate tasks are not checked. A foreach child is decided as `key[index]`. These reviews are not posted to chat.
- **Check rules from the pack (ADR 0050):** the files the checks read (lint configuration, architecture rules, thresholds) can ship in a pack instead of the repository the agent edits. `Pack.spec.checkRules.digest` pins a bundle pushed with `bloomery check-rules push`; admission rejects a digest the server does not hold, and changing the rules is a new Pack revision. The run snapshot freezes `checkRules` (pack → digest) for every pack the project uses, and the JobSpec's verify section lists them as `rules: [{pack, digest}]` (agent tasks and integrate tasks that verify or fix conflicts), so the JobSpec digest names the rules a task was checked with. The runner fetches each bundle (`FetchCheckRules`, only digests the leased JobSpec names), checks its digest, writes it outside the workspace and mounts it read-only at `/bloomery/check-rules/<pack>`, named by `$BLOOMERY_CHECK_RULES`; verify commands read it from there. A sandbox provider that cannot enforce a read-only mount refuses it (`sandbox.ErrNotSupported`), so the process sandbox cannot run tasks with check rules.
- **Holdout checks (ADR 0058):** `Pack.spec.holdout: {digest, run}` pins a bundle of checks agents never see, pushed with `bloomery holdout push` and kept with check rules; admission rejects a digest the server does not hold or an empty command. The run snapshot freezes `holdouts` (pack → `{digest, run}`) and an **agent** task's JobSpec lists them as `verify.holdouts: [{pack, digest, run}]`. A holdout turns on the fresh-sandbox step (ADR 0051): only after the agent's sandbox is destroyed does the runner fetch the bundles (`FetchCheckRules`, only digests the leased JobSpec names) and mount them read-only at `/bloomery/holdout/<pack>` in the new sandbox, never in an agent's. After the project's fresh checks pass (when `verify.freshSandbox` is on), each `run` command runs in the commit's work tree with `$BLOOMERY_HOLDOUT` set to its directory. Its output is discarded; the task log says only `passed` or `failed`, and the attestation records `holdouts: [{pack, digest, passed, durationMs}]`. A failure fails the task with `holdout_failed`, nothing is pushed, and there is no fix round. Integrate tasks do not run holdouts.
- **Secrets never reach the branch (ADR 0032):** before any agent or script task commits, the runner scans the files it changed with Betterleaks' default rules. Inline `gitleaks:allow`/`betterleaks:allow` comments are ignored, and the harness state directory is skipped because it is never committed. A dependency version keyed by a package name ending in "password" or "passwd" (`"parse-passwd": "^1.0.0"` in a lockfile) is not a finding (Betterleaks' own fix, backported, ADR 0032). Lock files and `node_modules` are scanned too: Betterleaks' path allowlist does not apply, since an agent writes them as well. A finding fails the task with `secret_detected` and nothing is pushed. The error lists `path:line (rule)`, never the secret. `Project.spec.verify.secretAllow` (globs) lists fixture paths to skip; it reaches the runner in the JobSpec's `scan` section. The task attestation records `secretScan: passed|failed`.
- **Secrets already in the repository (ADR 0054):** before an agent task's sandbox is created, the runner scans the files git tracks in its checkout the same way (same rules and skips, in batches of up to 32 MiB), remembering the result per base commit and allow list in memory. Policy `scan.onBaseSecret` (ordered `off` < `warn` < `fail`, default `warn`) decides: `warn` names the findings in the task log and the agent runs; `fail` fails the task with `base_secret_detected` before the agent starts. Script and integrate tasks are not scanned. The attestation records `baseSecretScan: {commit, result: passed|warned|failed, findings}`.
- **Secrets never reach logs or reports (ADR 0033):** the runner cuts output at line ends and replaces every secret the same detector finds with `[REDACTED]` before task logs leave it; a batch it cannot check is withheld. Check output in the verify report is redacted before upload; the agent's fix rounds still see it in full inside the sandbox.
- **Checks leave the work tree alone (ADR 0065):** before each round's checks the runner records the tree the work tree would commit (a scratch index, the task's index untouched); afterwards it removes the files the checks added and restores the ones they changed or removed, so bytecode, coverage and build output never reach the commit and a fix round starts from the agent's work. Files `.gitignore` excludes and git does not track are left alone. The task log names what was put back; a failure is `workspace_failed`.
- Details (ADR 0013): a standard check with no project command is `skipped`, a required one fails the task with `check_missing`; every check runs every round; the report is uploaded as artifact `verify-report` (never committed), for failed tasks too; protected paths (`**` globs) are checked after every agent round, verify or not, and fail at once; failure codes `verify_failed`, `check_missing`, `protected_path_modified`.

### 17.2 Independent verification

Runner results serve **fast fixing**. The source of truth is **independent CI** (a `wait` node waiting for a pipeline signal). The run attestation records both: the runner result and the CI result.

- **Fresh sandbox (ADR 0051):** with policy `verify.freshSandbox` (JobSpec `verify.freshSandbox`), once the fix loop passes the runner commits locally, destroys the agent's sandbox and checks the commit again in a new work tree (`git worktree add`: only committed files) and a new sandbox from the same template, with the check rules and the JobSpec's egress but not the MCP gateway, after the template's setup and the data plan again. Only a passing commit is pushed; that run is the verify report (`freshSandbox: true`) the attestation covers. A failure there fails the task with `verify_failed` and no fix round. An integrate task does the same when an agent resolved conflicts in its sandbox. `task.timeoutMinutes` bounds all of a task's sandboxes together.

### 17.3 Artifact contract

- `produces: [spec]` together with the pack's `artifactTypes` definition (path, `requiredHeadings`, JSON Schema for JSON/YAML artifacts).
- The run snapshot freezes the packs' artifact types. In the JobSpec each `produces` entry becomes `{type, path}`: a pack artifact type gives its path; any other entry is itself a workspace-relative path (ADR 0012). A declared artifact that is missing fails the task.
- The contract check is a standard check (`contract`), implemented in the runner, with no LLM call.

---

## 18. Branching strategy and SCM integration

### 18.1 Branches

- Each run has an integration branch `bloomery/run-<shortid>`, created from `project.defaultBranch` at the commit current at run creation (recorded in the snapshot as `baseCommit`). `baseCommit` is read only when the workflow has `agent`, `script`, `foreach` or `action` nodes; the first runner push creates the run branch from it (ADR 0012).
- Sequential agent or script nodes work directly on the run branch (`baseRef = pushRef = run branch`).
- Foreach children: each child gets a branch `bloomery/run-<id>-<node>-<visit>-<index>` created from the run branch (a sibling of the run branch: git cannot hold both `x` and `x/y`; ADR 0020).
- Once every foreach child succeeds, the engine enqueues a **system task `integrate`**. The runner merges the child branches into the run branch sequentially (`git merge --no-ff`, in index order).
  - On conflict, per `integrate.onConflict`: `fail` (node failed, report conflicting files) or `agentFix` (run an agent to fix conflicts with a standard prompt).
  - **`agentFix` (ADR 0047):** allowed only when the foreach template is an `agent` node. The integrate JobSpec carries that agent's section with the fixed prompt `engine.ConflictFixPrompt`, under the foreach's effective policy, the template's `sandbox` and `dataPlan`, and a model budget capped like an agent task's; the task needs a runner with that harness. On a conflict the runner leaves the merge in progress and runs the agent once on it in the sandbox (work tree mounted, git directory outside), naming the branch and the conflicting files. Outside the sandbox it then requires no `<<<<<<<`/`>>>>>>>` marker left in those files, no protected path among the files the agent changed (always fail, no review), and a clean secret scan of them, and commits the merge with the task trailers. Any failure fails the task with `merge_conflict` and pushes nothing; with the budget spent no agent runs. `outputs.resolved` and the attestation's `conflictsResolved` list `{branch, files}` per resolved merge. With `integrate.verify` the checks run once, on the final commit, in the same sandbox.
  - As built (M7): the integrate task runs on a runner without a sandbox (git only). Each merge commit carries the task trailers, so a re-leased task that already pushed reuses its result. A conflict aborts the merge, nothing is pushed, and the task fails with code `merge_conflict` and the message `merging <branch> into <run branch> conflicts in: <files>`, which becomes the foreach's and the run's error.
  - **Verify after integrate (ADR 0045):** with `integrate.verify: true` on the foreach, or policy `verify.afterIntegrate`, the integrate task runs the checks on the merged commit before pushing it: build, test, contract (skipped: nothing is produced), then `verify.requiredChecks`, with the project's `verify.commands`, in a sandbox built from the foreach template's `sandbox` and `dataPlan` under the foreach's effective policy (its isolation also places the task). No fix round runs. A failed check fails the task with `integrate_verify_failed` and pushes nothing; the verify report is uploaded and summarised in the task attestation either way.
- **Base drift detection:** before integrating and before opening an MR, compare the current `defaultBranch` with `baseCommit`. If they differ, emit a `branch.moved` event and apply `spec.onBaseMoved: ignore | rebase | fail` (default `ignore`; the MR will report conflicts itself).
  - As built (M7): checked by the integrate task (on the runner, against the fetched default branch) and by `scm.openMergeRequest` (on the server, via `GetBranchHead`). The task reports `outputs.baseMoved {defaultBranch, baseCommit, head}` and the server emits `dev.bloomery.branch.moved` when it records the result. `onBaseMoved: fail` fails the task (and the node and run) with code `base_moved`; `ignore` goes on. `rebase` is not in v0.1 (the schema accepts `ignore | fail`; BACKLOG).

### 18.2 SCMProvider

```go
type SCMProvider interface {
    Info() SCMInfo
    IssueToken(ctx context.Context, repo RepoRef, scope TokenScope) (Token, error) // short-lived, branch-prefix restricted if the SCM supports it
    RevokeToken(ctx context.Context, repo RepoRef, tokenID string) error             // ADR 0070; Token.ID, idempotent; ErrTokenNotHeld
    OpenMergeRequest(ctx context.Context, req MRRequest) (MR, error)
    CommentMergeRequest(ctx context.Context, mr MRRef, body string) error
    CommentIssue(ctx context.Context, repo RepoRef, number, body string) error   // ADR 0029
    GetBranchHead(ctx context.Context, repo RepoRef, branch string) (string, error)
    SetCommitStatus(ctx context.Context, repo RepoRef, status CommitStatus) error // ADR 0060; ErrNotSupported without statuses
    VerifyInboundWebhook(r *http.Request) (InboundEvent, error) // a signal, or an issue event (ADR 0029)
}
```

- `local` (v0.1): bare repos on disk; an "MR" is stored as a DB record. Used for e2e tests.
- `gitlab` (v0.1): project access token or service account, MR API, webhook verification via `X-Gitlab-Token`, maps pipeline events to signals `ci.pipeline.succeeded|failed` with payload `{ref, sha, pipelineId}`.
  - As built (M7): config `{url, tokenEnv (GITLAB_TOKEN), webhookSecretEnv (GITLAB_WEBHOOK_SECRET), tokenMode: service | projectToken, timeout}`; secrets named by the `*Env` keys and read through the host (ADR 0038). `projectToken` creates a `write_repository` Developer token per lease (GitLab expiry is a whole day; tokens cannot be limited to a branch prefix, so protect the default branch). The runner sends tokens to git as HTTP Basic (`oauth2:<token>`: `scm.Token.GitUser` names another user name when a provider needs one, and the lease carries it as `Credentials.scm_token_user`; ADR 0061). GitLab has no idempotency keys: the key is kept as a hidden marker in the MR description and open MRs of the same branches are searched first. Only finished pipelines (`success`, `failed`) map to signals (payload also carries `status`; tag pipelines have no branch); a merged merge request maps to `scm.mr.merged`; labels added to an issue (Issue Hook) and a new comment on an issue (Note Hook), confidential ones included, map to `InboundEvent.Issue` (ADR 0056: the label sets before and after give `AddedLabels`; comments on merge requests, edited comments and system notes are ignored; the issue's author is looked up by id when it is not the sender); other verified events return `ErrIgnoredEvent` and are acknowledged with 202. Tests use the in-memory `gitlabtest` API; `TestRealGitLab` runs read-only calls when `GITLAB_URL`, `GITLAB_TOKEN` and `GITLAB_TEST_PROJECT` are set.
- `github` (ADR 0028): GitHub or GitHub Enterprise Server through the REST API. Config `{apiURL (https://api.github.com), tokenEnv (GITHUB_TOKEN), appId, privateKeyEnv (GITHUB_APP_PRIVATE_KEY), webhookSecretEnv (GITHUB_WEBHOOK_SECRET), ciApp (github-actions), ciWorkflows, timeout}`; secrets named by the `*Env` keys and read through the host (ADR 0038). With `appId` the provider authenticates as a GitHub App: it finds the installation per repository and mints installation tokens limited to that repository, `contents: read, pull_requests: write, issues: write, actions: read, checks: write` for its own calls (cached) and `contents: write` alone per lease for the runner, so an agent's credential cannot open or merge pull requests. Without `appId` the token is used for both, like GitLab's `service` mode. Tokens cannot be limited to a branch prefix; protect the default branch with a ruleset. Idempotency uses the same hidden body marker as GitLab; `MR.ID` is the pull request number. Webhooks: `X-Hub-Signature-256` (HMAC-SHA256 of the body), `X-GitHub-Delivery` as delivery id; with GitHub Actions (the default `ciApp`) a completed `workflow_run` decides for its whole commit (ADR 0035): a run that ended `failure|timed_out|cancelled|action_required|startup_failure` maps to `ci.pipeline.failed` at once, and once every workflow run on the commit (only those named in `ciWorkflows`, when set) has completed `success|skipped|neutral` the last one maps to `ci.pipeline.succeeded`, found by listing the commit's runs; the payload has GitLab's keys (`pipelineId` is the workflow run id) plus `name` and `url`. For another `ciApp`, a completed `check_suite` of that app maps on its own, with the same conclusions; a merged pull request maps to `scm.mr.merged`; a labeled issue or a new issue comment maps to `InboundEvent.Issue` (ADR 0029); everything else is ignored. Tests use the in-memory `githubtest` API, which checks App JWTs and token permissions.
- `bitbucket` (ADR 0061): Bitbucket Cloud through REST API 2.0. Config `{apiURL (https://api.bitbucket.org/2.0), tokenEnv (BITBUCKET_TOKEN), webhookSecretEnv (BITBUCKET_WEBHOOK_SECRET), ciKeys, timeout}`; secrets named by the `*Env` keys and read through the host (ADR 0038). The token is a repository, project or workspace access token (bearer; app passwords and personal API tokens are not supported); `IssueToken` hands it to the runner with `GitUser: x-token-auth`, the user name Bitbucket takes access tokens under over HTTPS, like GitLab's `service` mode, and it cannot be limited to a branch prefix: restrict pushes to the main branch. `GetBranchHead` tells a missing branch from a missing repository by reading the repository on a 404. Idempotency uses the same hidden description marker as GitLab, found among open pull requests of the same branches (`q` filter); `MR.ID` is the pull request id and `MR.SourceSHA` the branch head read first (pull requests show short hashes). `SetCommitStatus` posts a build status with `key` = `name` = the status name, `SUCCESSFUL|FAILED`, the title as description, the link as `url` and the branch as `refname`; Bitbucket overwrites the status of the same key. `CommentIssue` is `ErrNotSupported`: Bitbucket Cloud removed its issue tracker and its API (20 August 2026), so there are no issue triggers; pull request comments are not issue events since Bitbucket numbers them apart. Webhooks: `X-Hub-Signature` must be `sha256=` + the hex HMAC-SHA256 of the body (other methods are refused), `X-Request-UUID` is the delivery id. Build status events (`repo:commit_status_created|updated`) decide the commit's CI as in ADR 0035: `FAILED|STOPPED` maps to `ci.pipeline.failed` at once, `SUCCESSFUL` to `ci.pipeline.succeeded` once every other counted build status on the commit is `SUCCESSFUL` (found by listing them), `INPROGRESS` is ignored; every key counts except `bloomery/evidence`, or only those in `ciKeys`. The hash comes from `links.commit.href`, the branch from `refname`, and the payload has GitLab's keys (`pipelineId` is the build status key) plus `name` and `url`. `pullrequest:fulfilled` in state `MERGED` maps to `scm.mr.merged` (its `sha` may be short); everything else is ignored. Tests use the in-memory `bitbuckettest` API; `TestRealBitbucket` runs read-only calls when `BITBUCKET_TOKEN` and `BITBUCKET_TEST_REPO` are set.
- Lease tokens are revoked (ADR 0070): `scm.Token.ID` names a token the provider can revoke (not a secret; empty when there is nothing to revoke), and `RevokeToken` revokes it, a token already revoked, expired or deleted counting as revoked. `gitlab` revokes `projectToken` tokens (`DELETE /projects/:id/access_tokens/:token_id`, in any mode); `github` with an App revokes the installation tokens it minted with `DELETE /installation/token`, authenticated with the token itself, which only the instance that minted it holds in memory until expiry, so another replica or a restarted one answers `ErrTokenNotHeld` (the ID is the expiry and a random part); configured tokens (`gitlab` `service`, `github` token, `bitbucket`) and `local` have no ID. The server records each token with an ID in `scm_tokens` (provider, ID, task, lease, repository URL, expiry, `attempted_at`, `revoked_at`; never the value) right after `IssueToken`, revoking it at once if that fails. A token is due once its task no longer holds its lease (the test of ADR 0068): `CompleteTask` and a new lease revoke the task's due tokens at once, and the lease upkeep loop (`RunLeaseUpkeep`, every 15 s, also revoking gateway keys and settling usage) revokes the rest, 64 per step, never-tried first then least recently tried; a failure is retried, `ErrTokenNotHeld` is left to the issuing replica, expired tokens are not tried. Over gRPC, `SCMToken.id` and `RevokeToken` were added; a plugin built before them returns no ID.
- Signal names are shared by every provider (`scm.SignalPipelineSucceeded`, `scm.SignalPipelineFailed`, `scm.SignalMRMerged` in `pkg/plugin/scm`), so a workflow waiting for CI does not depend on the SCM.
- When opening an MR: include an auto-generated description (run summary, evidence links). Once the run attestation exists, comment the verification result.
  - As built (M7): a server loop (`runs.MRCommenter`, one per replica) claims a merge request whose run has a run attestation and no `verification_commented_at` (`FOR UPDATE SKIP LOCKED`), verifies the run's bundle with the server's keys, comments the verdict with attestation counts and the offline command, and marks it in the same transaction with audit `mr.comment` and event `dev.bloomery.mr.verification_commented`. A failed comment is retried on the next poll; a crash between comment and commit repeats the comment (at least once).
- Evidence status (ADR 0060): at the same moment, `runs.MRChecker` (one per replica, its own claim on `merge_requests.check_reported_at`, migration 0028) calls `SetCommitStatus` on the commit the merge request was opened at (`source_sha`, `Ref` = its source branch) with the name `bloomery/evidence` (`scm.EvidenceStatusName`), state `success` only when the run succeeded and its evidence verifies (else `failure`), a one-line title (`Evidence verified; run succeeded`), the verification comment as summary and, with `publicURL`, a link to `<publicURL>/runs/<id>?tab=evidence` (the run page keeps its tab in the URL); the run id is the external id. `github` writes a check run with an App (updating its own check run of that name and external id on a repeat; installation tokens gain `checks: write`) and a commit status with a token (GitHub lets only Apps write check runs); `gitlab` writes an external job on the branch's pipeline (description = title, target URL = link); `bitbucket` writes a build status keyed by the name (description = title, URL = link), overwritten on a repeat; `local` records it in the repository's git directory. `ErrNotSupported` (including plugins built before ADR 0060, whose plain `Unimplemented` the adapter maps to it) marks it done with nothing recorded; another error retries after 10s doubling to 1h, without holding up other merge requests, and after 12 attempts, or at once on `ErrNotFound`, gives up with audit `mr.check.abandoned` and event `dev.bloomery.mr.check_abandoned` (`reason`: `attempts` or `notFound`; the error is logged, not stored). Success is audited as `mr.check` with event `dev.bloomery.mr.check_reported` in the marking transaction. The `gitlab` provider ignores a Pipeline Hook whose jobs are all `bloomery/evidence` (the external pipeline GitLab creates for the status alone), so the status never becomes a CI signal; on GitHub `ciApp` must not name Bloomery's own App; `bitbucket` never counts the `bloomery/evidence` build status as CI.

---

## 19. Evidence (attestation)

### 19.1 Format

- **DSSE** envelope: `payloadType = "application/vnd.in-toto+json"`, signature over `PAE(type, body)`, where `PAE = "DSSEv1" SP LEN(type) SP type SP LEN(body) SP body`.
- The payload is an **in-toto Statement v1** (`_type: https://in-toto.io/Statement/v1`).
- `keyid` = `sha256` of the public key (lowercase hex).

### 19.2 Three statement types

| Predicate type | Signed by | Subject | Predicate (summary) |
|---|---|---|---|
| `https://bloomery.dev/attestation/task/v0.1` | Runner | commit (`gitCommit`), artifacts (`sha256`) | `jobspecDigest`, `runnerId`, `isolation`, harness and version, model, `attempts`, `verifyReport` (digest + summary; `freshSandbox` when the checks ran in a fresh sandbox, ADR 0051), `usage`, `startedAt/finishedAt`, `protectedPathsCheck`, `protectedChanges` (ADR 0040), `secretScan`, `changes` (files, counts, truncated; ADR 0046: the server rejects a result that differs), `conflictsResolved` (branch, files; ADR 0047), `modelProviders` (ADR 0049), `skills` (name, digest, `source`; ADR 0076), `mcpServers` (name, spec digest, `source`: image or URL; ADR 0049, 0076), `knowledge` (documents read: source, scope, document, version, digest), `mcp` (calls per tool) |
| `https://bloomery.dev/attestation/node/v0.1` | Server | digests of task attestations | `runId`, `nodeKey`, `visit`, `approvals[]` (user, decision, time), `effectivePolicyDigest`, `budget` |
| `https://bloomery.dev/attestation/run/v0.1` | Server | digests of node attestations, final commit, MR | `workflowRevision`, `snapshotDigest`, `source` (ADR 0041), `ciResult`, `cost`, `outcome` |

Digest chain: run → node → task → commit/artifact.

### 19.3 Signer

```go
type Signer interface {
    KeyID() string
    PublicKey() crypto.PublicKey
    Sign(ctx context.Context, payload []byte) ([]byte, error)
}
```

- `file` (v0.1): Ed25519 key on disk. Only for dev, or for runners once they have container-or-better sandboxes.
- `kms` (v0.2), `sigstore` (v0.2, with a self-hosted Rekor as transparency log).

### 19.4 Verification

- `bloomery evidence export <runId> > bundle.json`: the envelopes plus the runner/server public keys valid at the time (trust bundle).
- `bloomery verify bundle.json [--trust keys.json]`: runs offline. Checks signatures, the digest chain, commit matching (if a local repo is available), and prints a report.
- The `VerifyRun(runId)` API does the same server-side. The UI shows the result.
- Task attestations from runners with `isolation: process` are marked **low-assurance** in the verification report.

### 19.5 Bundle and chain details (as built, ADR 0006)

- The digest a parent names is `sha256` of the child envelope's **payload** (the statement bytes), lowercase hex, so re-signing does not change the chain. Subjects: `git+commit` (`{gitCommit: sha}`), `artifact:<name>` (`{sha256}`), `attestation:task/<taskId>` and `attestation:node/<nodeKey>` (`{sha256}`), `merge-request:<ref>`.
- The runner signs the task attestation after the task, outside the sandbox, and sends it with `CompleteTask` (failed tasks too). The server refuses a result without one, or whose envelope is not signed by that runner's registered key, or whose predicate does not state the lease's task, run, runner, isolation and JobSpec digest and the result's outcome, or whose subjects are not exactly the result's commit and artifacts. It is stored in the completion transaction. The lease carries the runner's id.
- The server signs a node attestation in the engine transaction that finishes the node (subjects: every task attestation of the node, all attempts; predicate: visit, status, approvals, digest of the frozen effective policy, cost) and a run attestation in the transaction that ends the run (subjects: the node attestations, the newest commit of a succeeded task, merge requests; predicate: workflow revision id, `sha256(JCS(snapshot))`, outcome, cost). Its key comes from `signer` in server.yaml (default: file signer at `./.bloomery/server-key.pem`, created on first start); every key used is kept in `server_keys`.
- CLI: `bloomery evidence export <runId> [-o file]`, `bloomery evidence verify-run <runId>` (server-side, keys the server holds), `bloomery verify <bundle> [--trust keys.json] [--repo dir] [--json]` (offline; `--trust` takes a bundle, `{keys: [...]}` or an array of keys; exit code 1 when invalid). `bloomery demo` writes `evidence.json` to its directory and verifies it.
- Bundle (`bloomery.dev/evidence/v0.1`): `{version, runId, attestations: [{kind, id, envelope}], keys: [{keyid, publicKey (PKIX DER), owner: server | runner:<id>, isolation}]}`. `kind`/`id` only locate an entry; checks use the signed payload.
- Verification checks per entry: a signature by a trusted key, payload type and statement type, predicate type for the kind, `runId` of the bundle, signed id equal to the locator, signer role (task: the key of the runner named in the predicate; node and run: a server key), optional commit lookup. Chain: exactly one run; every attestation subject of the run and nodes exists with the same digest; every task and node is referenced. Errors are reported on the entry at fault; a damaged entry (bad signature, undecodable, JSON syntax error) is reported alone, without knock-on errors on its parent or children.

---

## 20. Audit log

- Append-only table `audit_log`. Each record has `hash = sha256(prev_hash || JCS(entry))`. Hash chains are per org.
- Audit is written in the same transaction as the action: apply resource, start/cancel run, approve/reject, raise budget, register or revoke runner, change permissions, install plugin.
- Periodically (hourly by default) the server signs a **checkpoint** `{org, lastId, lastHash}` and stores it alongside. An EventSink plugin can push checkpoints to WORM storage.
- DB permissions: the application role has no `UPDATE/DELETE` on `audit_log` (set up in a migration).
- `bloomery audit verify` checks the hash chain and checkpoint signatures.
- As built (ADR 0006): a checkpoint is a DSSE envelope (`application/vnd.bloomery.audit-checkpoint+json`) over `{orgId, lastId, lastHash, at}` signed by the server signer, stored in `audit_checkpoints`; the server signs one per org at start and every `audit.checkpointInterval` (default 1h) when the head moved. Verification recomputes the chain, then checks each checkpoint's signature against `server_keys` and that the chain still holds the checkpointed entry with the same hash, so a rewritten (re-hashed) or truncated tail is caught at the checkpoint. Migration 0006 revokes `UPDATE, DELETE, TRUNCATE` on `audit_log` and `audit_checkpoints` from `PUBLIC` and the migrating role, and adds triggers refusing them even for the owner; only a superuser can bypass both (`session_replication_role = replica`), and the chain then shows it. Run the server with a role that is neither superuser nor table owner in production.

---

## 21. Events and webhooks

- Format: **CloudEvents 1.0**, `type = dev.bloomery.<domain>.<action>`, for example:
  - `dev.bloomery.run.started`, `dev.bloomery.run.completed`
  - `dev.bloomery.node.completed`
  - `dev.bloomery.approval.recorded`
  - `dev.bloomery.artifact.created`
  - `dev.bloomery.budget.exceeded`
  - `dev.bloomery.branch.moved`
  - `dev.bloomery.mr.verification_commented`
  - `dev.bloomery.mr.check_reported`, `dev.bloomery.mr.check_abandoned` (ADR 0060)
  - `dev.bloomery.runner.unhealthy`
  - `dev.bloomery.skill.pushed`, `dev.bloomery.skill.approved`, `dev.bloomery.mcp.approved` (ADR 0025, 0027)
  - `dev.bloomery.mcp.pin_mismatch`: the runner's MCP gateway refused an unpinned tool or saw a pinned tool change; also audited as `mcp.pin_mismatch`
  - `dev.bloomery.identity.linked`, `dev.bloomery.identity.unlinked` (ADR 0029)
  - `dev.bloomery.schedule.skipped`, `dev.bloomery.schedule.rejected` (ADR 0036)
  - `dev.bloomery.approval.posted`: an approval request was posted to chat (ADR 0037); also audited as `chat.post`
- **Transactional outbox:** events are inserted into `outbox` in the same transaction as the state change. The dispatcher reads with `SKIP LOCKED` and delivers to sinks.
- **Outbound webhooks:** header `Bloomery-Signature: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>` against forgery and replay (receivers check `t` within ±5 minutes; `pkg/webhooksig` signs and verifies it). Retries with exponential backoff plus jitter, up to 24 hours. A `webhook_deliveries` table allows inspection and redelivery.
- **Inbound hooks:** `POST /hooks/<provider>/<webhookId>` → `SCMProvider.VerifyInboundWebhook` → create a `signal` → wake up runs with a matching `wait` node. An event with `InboundEvent.MergedMR` also marks that merge request merged (§22.2, ADR 0022). A provider that sends a delivery id fills `InboundEvent.DeliveryID` (GitLab: `Idempotency-Key`, or `X-Gitlab-Event-UUID` before 17.4; GitHub: `X-GitHub-Delivery`); the server remembers ids for 30 days in `inbound_deliveries` and answers a repeated id with `202 {"duplicate":true}` without signaling again (M9).
- **Generic CI webhook (ADR 0057):** CI outside the SCM (Jenkins, Buildkite…) posts results to `POST /hooks/ci/<project>`, whatever SCM holds the repository; `ci` is reserved and cannot name an SCM or tracker provider. The project must set `Project.spec.ci: {webhookSecretEnv}`, a secret name starting with `BLOOMERY_CI_` resolved through the host on each request (ADR 0038); a project without it answers 404 like an unknown one, and an unset secret or one shorter than 16 bytes is a server error (500, logged). The body is signed like outbound webhooks (`Bloomery-Signature`, ±5 minutes, constant-time compare; 401 otherwise) and the signed `(t, body)` is the delivery id, so a replay inside the window is a duplicate. The body is `{ref, sha, status, name?, url?}`, unknown fields refused (400): `status` `succeeded|failed` maps to `ci.pipeline.succeeded|failed`, `ref` is a branch (with or without `refs/heads/`; not a tag), `sha` a full commit id (lower-cased), `url` http(s) only. The result becomes the `InboundEvent` an SCM provider would send, with payload `{ref, sha, status, name, url}`, and is delivered by the same code (audit `run.signal` by `hook/ci`), so `wait`, `failOn` and the commit rule of ADR 0035 apply unchanged.
- **Issue triggers (ADR 0029):** a provider may map an issue or comment to `InboundEvent.Issue` instead of a signal (`github`: `issues` labeled, `issue_comment` created; `gitlab`: Issue Hook whose labels gained titles, Note Hook created on an issue, confidential variants included; ADR 0056). `IssueEvent.AddedLabels` lists every label added, since GitLab reports one change that may add several. Events from bots are ignored. A comment whose first line is `/bloomery link <code>` completes an identity link (§11.1); `/bloomery run <workflow>` starts that workflow, and adding a label starts every workflow of the project whose `spec.triggers.issue.label` matches (case-insensitive). The run's actor is the user linked to the sender, so authorization and separation of duties apply as for any `StartRun`; inputs come from the trigger's templates; the idempotency key is `<provider>:<delivery id>:<workflow>`. The server replies on the issue, best effort (`Provider.CommentIssue`), with the run (linked under `publicURL` when set) or the reason nothing started: an unlinked login, a workflow without `triggers.issue`, a rejected start. The hook answers `202 {"runs":[…]}`. **As built (ADR 0041):** every run records its source (`manual`, `schedule`, `issue`, `tracker`) in its snapshot, its `run.create` audit entry, `Run.source` and the run attestation, and the Policies' `whenStartedBy` layers for that source apply (§10.1). In a run from `issue` or `tracker` every input is untrusted (`Run.untrusted_inputs`): an agent prompt's expression that reads one renders inside `<untrusted-input name source>` blocks (tags inside the value neutralised), the JobSpec's agent section gets `untrustedInput: true` and the runner tells the agent in its system prompt to treat those blocks as data; a script node whose `run` template reads one fails with `untrusted_input_in_script`.
- **Scheduled runs (ADR 0036):** `Project.spec.schedules` maps a name to `{workflow, cron, timezone, inputs}`: the project's own workflow or a pack's, five cron fields or `@hourly|@daily|@weekly|@monthly|@yearly` (no `@every`), an IANA zone (default UTC) and literal inputs. Admission checks names, expressions and zones, and requires whoever applies a project with schedules to be its member, because the runs start as the author of the project's current revision; authorization is checked again at each fire. Every server process ticks every 30 seconds and, per schedule, takes the latest slot due after its last recorded slot (or after the revision, for one never fired); missed slots are not replayed. The slot is claimed in `schedule_fires (project, schedule, slot)` in the transaction that creates the run, so replicas start it once. A slot whose previous run is still going is `skipped`; a missing workflow, invalid inputs or a refused start makes it `rejected`; both are audited (`schedule.skip`, `schedule.reject`) and evented. The run's `run.create` audit entry names the schedule. `RunService.ListSchedules` (`bloomery schedule list --project P`, project viewers) shows the owner, next slot and last outcome.
- **Approvals in chat (ADR 0037):** `Project.spec.chat: {provider, channel}` sends the project's approval requests to a channel of a `chat.Provider` configured on the server (`chat:` in server.yaml; builtin `slack` and `teams`). Every server process polls `chat_messages`: it posts one message per visit of a `human` node waiting for approval (claimed with `SKIP LOCKED`; a crash between posting and committing can post twice) and updates it when decisions arrive or the visit stops waiting, after which the row is closed. A missing channel, or ten failed attempts with backoff, closes the row with the error. Messages show the run, node, visit, the role and count still needed, decisions so far, a link under `publicURL`, and mention role holders who may still decide and have linked their chat id; a node with a form shows no buttons. Callbacks arrive at `POST /chat/<provider>`, authenticated by the provider (Slack: `X-Slack-Signature`, five-minute window; Teams, ADR 0062: the Bot Connector's JWT, checked against its OpenID keys for issuer, the bot's app id as audience, expiry and the activity's `serviceUrl`, from the configured tenant). The sender's chat id must be linked to a Bloomery user through identity links (§11.1: `bloomery identity link slack --login <member id>`, then `/bloomery link <code>` in Slack; Teams links the Entra object id, sent to the bot as `link <code>`); the decision is `RunService` approve or reject as that user with every API check, and only for the visit the message names (an earlier visit's message is answered "out of date"). Reject asks for the comment in a dialog (Teams: a form opened in the card), and so does Approve when the policy requires a comment (`chat.Approval.CommentRequired`, ADR 0059). Replies go privately to the sender.
- **Issue trackers (ADR 0039):** `Project.spec.tracker: {provider, project}` connects the project to a project of a `tracker.Provider` configured on the server (`trackers:` in server.yaml; builtin `jira`, REST v2 for Cloud and Data Center). Its webhooks arrive at the same `POST /hooks/<provider>/<project>`; a name may be an SCM or a tracker, not both. The provider checks the signature (Jira: `X-Hub-Signature`, HMAC-SHA256, required), maps an added label or a new comment to a `tracker.Event` and re-reads the issue; events from apps and from its own account are ignored, as are issues of another tracker project (400). From there the issue flow of ADR 0029 applies unchanged: identity links (`bloomery identity link jira --login <account id>`), `/bloomery run <workflow>`, labels matching `triggers.issue.label`, the linked user as actor, idempotency key `<provider>:<delivery id>:<workflow>`, replies on the issue (Markdown, converted by the provider). Each run started this way gets a `tracker_issues` row in the transaction that creates it. Every server process polls them (`SKIP LOCKED`): when the run's status or its number of merge requests differs from what the issue last showed, it upserts a link to the run (under `publicURL`; resolved once the run ends) and one per merge request, and when the run ends posts one comment with the outcome, the merge requests and how to verify the evidence, audited as `tracker.comment` with event `dev.bloomery.tracker.commented`. A missing issue, or ten failed attempts with backoff, closes the row.
- **Ticket transitions (ADR 0064):** `Project.spec.tracker.transitions: {started, review, succeeded, failed}` names, per stage, the status a ticket moves to: `started` when the run is created, `review` at its first merge request, `succeeded`, and `failed` (failed or cancelled); a stage left empty moves nothing. They are frozen in the run's `tracker_issues` row when the run starts (migration 0030). The sync loop computes the stage from the run's status and merge requests and calls `Transition` only when the stage is past `shown_stage`, so a ticket moves once per stage and never back. Order: links, transition, final comment. A failed call is retried with the loop's backoff; `ErrNoTransition` (no transition reaches the status, or the tracker refused it) is not, and the sync goes on. Audit `tracker.transition` / `tracker.transition.skipped` with events `dev.bloomery.tracker.transitioned` / `dev.bloomery.tracker.transition_skipped` (run, provider, issue, stage, status, and the reason when skipped). `jira`: reads the status, lists the issue's transitions and takes the first whose `to.name` matches case-insensitively; a 400 on the move is `ErrNoTransition`.
- `EventSink` plugins: Kafka, NATS, Slack (community).
- As built (M6): `events.Sink` is `Info()` plus `Deliver(ctx, deliveryID, Event) error`, one attempt per call; wrapping `events.ErrPermanent` stops retries (the webhook sink does so for 4xx other than 408/429). The dispatcher (in every server process) claims outbox rows with `SKIP LOCKED`, inserts one `webhook_deliveries` row per matching sink (`types` are `path.Match` patterns) and marks the row dispatched in the same transaction; due deliveries are claimed with a 2-minute attempt lease, so a crash mid-attempt retries. The n-th failure waits `min(retryBase·2^(n−1), retryMax)` ±20% jitter (defaults 30s, 1h) and the delivery fails once an attempt would start more than `retryFor` (24h) after the event. CloudEvents `id` is the outbox id (stable across retries, for dedupe), `source` defaults to `/bloomery`; headers `Bloomery-Delivery` and `Bloomery-Event` accompany the signature. The webhook secret is named by `secretEnv` and read through the host at each delivery (ADR 0038). `bloomery events deliveries` and `bloomery events redeliver ID` (AdminService, org-admin) inspect and requeue deliveries; a redelivery is audited.
- As built (ADR 0071), retention: every server process prunes at start and hourly, in batches of 1000 (`FOR UPDATE SKIP LOCKED`, so replicas prune at once), measuring age on the database clock. A delivery is deleted once finished (`succeeded` or `failed`) longer than `retention.events` (default 30 days) ago; a pending one, redelivered ones included, never. An outbox row is deleted once dispatched longer than `retention.events` ago and none of its deliveries remain; an undispatched row never. Idempotency keys go after `retention.idempotencyKeys` (default 7 days, §24). A negative retention keeps those rows forever; a positive one must be at least 24h. Pruning is housekeeping of bookkeeping rows: no audit entry or event. `audit_log` is never pruned (§20).
- As built (M6), inbound: the webhook id is the **project name**; the project's repository must be on `<provider>`. The provider plugin authenticates the request (no Bloomery token; body ≤ 1 MiB) and maps it to `{signal, branch, payload}`. Every running run of the project on that branch (every running run when no branch is given) gets the signal, sent by `hook/<provider>`, audited and evented like `SendSignal`; the wait node's `match` decides whether it fires. Answers: 202 with the signal ids, 401 when verification fails, 404 for an unknown provider/project or a provider without webhooks, 400 for an event without a signal name. No builtin provider verifies webhooks yet (`local` has none; GitLab in M7).
- CI results and the run's commit (ADR 0035): the engine takes the run branch's head from task results (the commit of the most recently finished task that pushed the run branch, else `baseCommit`) and exposes it as `run.commit`. A `ci.*` signal whose payload has a `sha` counts for a `wait` only when the sha is that head, so a result for an earlier push never lets the run continue past a later one; a `ci.*` signal without a sha (sent by hand) and a run without a commit (a workflow that never touches the repository) accept any. `failOn` lists signals that fail the wait with code `signal_failed` under the same rules, so a failed CI does not wait for the timeout.

---

## 22. Observability and process metrics

### 22.1 Technical

- OpenTelemetry traces: spans `run` → `node` → `task` → (on the runner) `sandbox.create`, `harness.run`, `verify.check`. Trace context is propagated via the JobSpec. Attributes follow the GenAI semantic conventions where applicable (model, tokens).
- Metrics: task counts by state, lease wait time, execution time, error rate by harness/provider, healthy runner count.
- Structured logs (slog), always including `run_id`, `node_key`, `task_id`.
- As built (M6): the engine is a reconciler, so no span stays open for a run. Ids are derived instead: the trace id is the run's UUID and the run, node and task span ids are hashes of their ids, so each span is emitted when its subject finishes (node and run spans after the reconcile transaction commits, the task span at `CompleteTask` from the runner's start/finish times) and still nests correctly. The JobSpec carries `trace.traceparent` naming the task span (it is inside the digest; it holds no secret), and the runner parents `runner.task` → `sandbox.create`, `harness.run`, `verify.check`, `artifacts.upload` to it. Export is OTLP/HTTP, off unless `telemetry.otlpEndpoint` is set (server and runner config). GenAI attributes and metrics are not done yet (BACKLOG); per-approver figures will not be exported with them (ADR 0059).

### 22.2 Process metrics (SQL views, `Metrics` API)

| Metric | Definition |
|---|---|
| `firstPassRate` | Share of agent NodeInstances that succeed at visit 1 without being rejected |
| `reworkAvg` | Average visit count minus 1, over nodes that looped |
| `approvalWait` | Median time from `waiting_approval` to a decision |
| `leadTime` | Median time from run creation to run `succeeded` |
| `costPerAccepted` | Total cost divided by the number of runs that ended with a merged MR (from SCM signals) |
| `autoRate` | Share of nodes completed without human intervention (excluding mandatory human nodes) |

Metrics can be filtered by project, workflow, pack and time range.

As built (M8, ADR 0022): `MetricsService.ProcessMetrics` computes these over top-level runs from the `metric_runs` and `metric_node_groups` views. A node is counted once per key (and foreach item) across its visits; `autoRate` counts succeeded non-human nodes without reviewer feedback or a raised budget. A merge request is accepted when the SCM reports it merged (`scm.InboundEvent.MergedMR`; GitLab "Merge Request Hook"), which stamps `merge_requests.merged_at` and emits `dev.bloomery.mr.merged`. Runs freeze their project's pack names for the pack filter. Metrics without samples are unset. A project filter needs read access; metrics across projects need org-admin.

**AI inventory (ADR 0049).** `MetricsService.AIInventory(project, since, until)` lists, per project, what the task attestations created in the period name: harnesses with their version, models with the providers the gateway routed them to, and Skills and MCP servers by digest with their approvals (scope, who, when) and their attested source (where the server fetched a Skill bundle from, an MCP server's image or URL; ADR 0076). Each row counts tasks and runs and gives the first and last use. It reads the signed statements, decoding the DSSE payload in SQL, so it lists what runners attested, not what the configuration says today. `bloomery report inventory --since --until [--project] -o table|csv|json` prints it; the CSV has one row per item and approval, for registers such as DORA's register of information. Authorization is that of the process metrics.

**Reviewer attention (ADR 0059).** `MetricsService.ApproverMetrics` takes the process metrics filter and returns, per person who decided on the selected runs and their subflows, in name order: decisions, approvals, rejections and the reject rate; the median time to decide, from the visit's `waiting_since` to the decision; the share of approvals without a comment; and the share of approvals in quick succession, recorded less than 60 seconds after the same person's previous decision in any run. The figures are for calibrating approval steps, not for rating people: only org-admins may read them (`metrics.approvers`), for any project, and the web UI shows them on the Metrics page to org-admins only, with totals across approvers first.

---

## 23. Plugin system

### 23.1 Extension points (interfaces in `pkg/plugin/...`, versioned)

| Interface | Version | Builtin in v0.1 |
|---|---|---|
| `sandbox.Provider` | v1alpha1 | `process`, `docker` |
| `data.Provider` | v1alpha1 | `none`, `seed` |
| `harness.Harness` | v1alpha1 | `mock`, `claude-code` |
| `scm.Provider` | v1alpha1 | `local`, `gitlab`, `github`, `bitbucket` |
| `chat.Provider` | v1alpha1 | `slack`, `teams` (builtin only: no gRPC adapter yet) |
| `secrets.Store` | v1alpha1 | `vault`, `file`, `aws-secretsmanager`, `gcp-secretmanager` (builtin only; ADR 0038, 0063) |
| `tracker.Provider` | v1alpha1 | `jira` (builtin only; ADR 0039) |
| `knowledge.Connector` | v1alpha1 | `git`, `files` (builtin only; ADR 0026) |
| `gateway.Gateway` | v1alpha1 | `passthrough`, `litellm` |
| `signer.Signer` | v1alpha1 | `file` |
| `artifact.Store` | v1alpha1 | `fs`, `s3` |
| `events.Sink` | v1alpha1 | `webhook` |
| `nodetype.NodeType` | v1alpha1 | the core nodes are written through this same interface |
| `action.Action` | v1alpha1 | `scm.openMergeRequest`, `scm.comment` |
| `policy.FieldSet` | v1alpha1 | the core fields |
| `cel.Library` | v1alpha1 | `artifact()`, … |
| `admission.Hook` | v1alpha1 | — |
| `verify.Check` | v1alpha1 | `build`, `test`, `contract`, `protectedPaths` |

### 23.2 Three ways to load plugins

1. **Builtin:** compiled into the binary, self-registered via `<interface>.Builtins.Register(name, factory)` (a typed `plugin.Registry`) in the `init()` of `plugins/...` packages. Uses **exactly** the public interface; no internal shortcuts. A factory is `func(ctx, cfg plugin.Config, host plugin.Host) (T, error)`: the host reads the secrets the config names (`tokenEnv: GITHUB_TOKEN`) from the environment or a secret store (ADR 0038). Plugins check them when built and read them again at each use, never keeping a copy, so a rotated secret is used without a restart.
2. **Out-of-process (gRPC, go-plugin):** each interface has a matching proto in `proto/bloomery/plugin/v1alpha1/`. An adapter package converts between the Go interface and gRPC on both sides. Plugins run as child processes, communicating via the handshake and mTLS provided by go-plugin. A plugin crash does not kill the core; only the related operation fails.
   As built (M9, ADR 0023): `pkg/plugin/grpcadapter` (`Serve` in the plugin binary, `Launch` on the host) covers sandbox, harness, scm, signer and gateway; a harness reaches its sandbox through a go-plugin broker connection the host serves per call; sentinel errors keep working with `errors.Is`. Plugins are declared in server.yaml/runner.yaml under `plugins: {<name>: {path, env}}` and used by that name; the child process gets only a minimal environment plus the variables named in `env`, resolved through the process's secrets when the plugin starts (ADR 0038). `examples/plugins/sandbox-echo` is the sample.
3. **Container step:** a `script` node or custom check runs an arbitrary image in the sandbox. No SDK needed.

Beyond that, the no-code level is Packs, Workflows, Policies and Skills.

### 23.3 Distribution

- External plugins are packaged as **OCI artifacts** (multi-platform binary plus a `plugin.yaml` describing the interface, version and config schema), signed with cosign.
- The `PluginInstall` resource pins by digest. The server downloads it, checks the signature against the trust policy, then starts it.
- Runners load plugins (sandbox, harness, data) through the same mechanism.
- As built (M9, ADR 0024): one OCI manifest per plugin, `plugin.yaml` as the config blob and one binary layer per platform (`bloomery plugin push`); signatures in cosign's classic `sha256-<hex>.sig` tag, verified with configured public keys before anything is written; binaries cached by digest. The server loads `PluginInstall` resources at start only when `pluginTrust.publicKeys` is set; runners declare OCI plugins in runner.yaml (`plugins: {name: {oci, digest, publicKeys}}`). `bloomery plugin verify` runs the same check by hand.

### 23.4 Conformance

- `conformance/<interface>/` is a test suite that runs against any implementation: `go test ./conformance/sandbox -args -provider=docker` or `-plugin=/path/to/binary` (as built: fetch an OCI plugin first with `bloomery plugin verify`). Every builtin of the out-of-process interfaces also runs its suite through the gRPC adapter. The sandbox suite checks that a `ReadOnly` mount is not writable, or that `Create` refuses it with `ErrNotSupported` (ADR 0050). The SCM suite checks that `SetCommitStatus` answers `ErrNotSupported`, or accepts a status and a repeat that replaces it and refuses an invalid status and an unknown commit (`ErrNotFound`); a plugin built before ADR 0060 reaches the host as `ErrNotSupported`. It also checks that `IssueToken` names the git user name the fixture expects (`scm.Token.GitUsername()`: `GitUser`, or `scm.DefaultGitUser` = `oauth2` when empty; ADR 0061), in process and over gRPC (`SCMToken.git_user`); a plugin built before ADR 0061 sends none and gets `oauth2`. It checks that `RevokeToken` with no ID does nothing and that a token with an ID, which must not contain its value, is revoked and revoked again without error (ADR 0070); GitHub App mode and GitLab `projectToken` mode run the suite too, with revocable tokens required.
- Builtin plugins must pass conformance in CI.
- The Go definitions in `pkg/plugin/<interface>/` are authoritative; the sketches in §13.1, §15.1, §18.2 and §19.3 summarize them. `harness.StateDir` (`.bloomery/harness`) is the workspace directory a harness may use for its own files; the runner never commits it. `harness.Config.OutputsSchema` carries the node's `outputsSchema` (§15.3, ADR 0074; `outputs_schema_json` over gRPC); the harness suite checks that every harness accepts it and that every `Config` field reaches a harness over gRPC. `pkg/plugin/harness/harnesskit` holds what harness plugins share: skill layout, MCP configuration in each CLI's format, parsing allowed-tool names, reading JSONL output, keeping the tail of a CLI's stderr to recognise a budget refusal (`Stderr`, ADR 0073). `sandbox.TemplateBuilder` (`BuildTemplate`, `RemoveTemplate`) is an optional interface for providers that bake templates into images (§13.4); conformance tests it when implemented. `sandbox.Attacher` is an optional interface for sandboxes that run helper services on their private network (§14). `sandbox.StdioAttacher` is an optional interface for sandboxes that run a digest-pinned helper whose stdin and stdout the runner holds, with no mounts and off the sandbox's network (stdio MCP servers as images, ADR 0076); conformance tests it when implemented. Four interfaces have no sketch elsewhere, and the host side of construction:

```go
// pkg/plugin/artifact
type Store interface {
    Info() Info
    Put(ctx context.Context, key string, r io.Reader) (Object, error) // returns size and sha256
    Get(ctx context.Context, key string) (io.ReadCloser, error)       // ErrNotFound
    Delete(ctx context.Context, key string) error
}
// pkg/plugin/action: runs on the server for `action` nodes
type Action interface {
    Info() Info
    Execute(ctx context.Context, req Request) (Result, error) // req: run, node, with, repo, run branch, SCM, idempotency key
}
// pkg/plugin/chat: approval requests in chat (ADR 0037)
type Provider interface {
    Info() Info
    Post(ctx context.Context, channel string, a Approval) (MessageRef, error) // ErrNotFound for an unknown channel; a.CommentRequired: approve asks for a comment (ADR 0059)
    Update(ctx context.Context, ref MessageRef, a Approval) error
    ReadInbound(ctx context.Context, r *http.Request) (Interaction, error)     // approve, reject, link, help; ErrUnauthenticated, ErrHandled, ErrIgnored
    WriteReply(ctx context.Context, w http.ResponseWriter, in Interaction, reply Reply)
}
// pkg/plugin/knowledge: where a KnowledgeSource's documents come from (ADR 0026)
type Connector interface {
    Info() Info
    Validate(source plugin.Config) error                                         // ErrInvalidSource; no I/O
    Sync(ctx context.Context, source plugin.Config, cursor string) (Changes, error) // Changes{Documents, Deleted, Complete, Cursor}
}
// pkg/plugin/tracker: issue trackers that start runs and follow them (ADR 0039)
type Provider interface {
    Info() Info
    ReadInbound(ctx context.Context, r *http.Request) (Event, error) // labeled or commented; ErrUnauthenticated, ErrIgnoredEvent
    Comment(ctx context.Context, issue IssueRef, markdown string) error
    Link(ctx context.Context, issue IssueRef, l Link) error          // upsert by l.ID; ErrNotFound
    Transition(ctx context.Context, issue IssueRef, status string) error // ADR 0064; no-op if already there; ErrNoTransition, ErrNotFound
}
// pkg/plugin/secrets: where named secrets are kept (ADR 0038)
type Store interface {
    Info() Info
    Get(ctx context.Context, path, key string) (Secret, error) // Secret{Value, Version, ExpiresAt}; ErrNotFound, ErrForbidden
}
func JSONField(raw []byte, key string) (string, error)     // a field of a secret holding a JSON object (file, AWS, GCP); errors never quote raw
// pkg/plugin: what a factory gets; the zero Host reads the environment
type Host struct{ Secrets Secrets }                    // Secrets.Secret(ctx, name) (string, error); ErrSecretNotSet
func (h Host) Var(name string) SecretVar               // Get(ctx) and Check(ctx), read through h each time
```

The server and runner implement `Secrets` in `internal/secrets`: names mapped under `secrets.values` come from a store, other names from the environment. Every mapped value is read at start-up (a failure stops the process); a value is reused until `secrets.refresh` (5m) passes or a minute before its lease ends, concurrent readers share one read, and when its store fails the last value is kept until its lease ends (or `maxStale`, 1h) with a warning. Values are never logged. Stores are built from the environment only. The database URL, join token and users file are read before any store and stay outside it.

### 23.5 Compatibility rules

- `v1alpha1`: breaking changes are allowed between minor releases, but must be recorded in the changelog.
- From `v1beta1` on: additive only, no removal or change of meaning. Breaking changes create a new interface version; the host supports both versions side by side.

---

## 24. API

Connect RPC, defined in `proto/bloomery/v1/`. Every RPC has a JSON/HTTP equivalent: `POST /bloomery.v1.RunService/StartRun`.

| Service | Main RPCs |
|---|---|
| `ResourceService` | `Apply`, `Get`, `List`, `Delete`, `ListRevisions`, `ListWorkflows`, `ExplainPolicy`, `ExportSchema` |
| `RunService` | `StartRun`, `GetRun`, `ListRuns`, `CancelRun`, `PauseRun`, `ResumeRun`, `SendSignal`, `RaiseBudget`, `WatchRun` (server stream), `ListArtifacts`, `GetArtifact`, `ListTasks`, `GetTaskLogs` |
| `InboxService` | `ListInbox`, `Approve`, `Reject`, `SubmitForm` |
| `EvidenceService` | `GetAttestations`, `ExportBundle`, `VerifyRun` |
| `ArtifactService` | `ListArtifacts`, `Download` (expiring signed URL) |
| `RunnerService` (for runners) | `Register`, `LeaseTask`, `Heartbeat`, `StreamLogs`, `UploadArtifact`, `CompleteTask` |
| `AdminService` | `CreateJoinToken`, `RevokeRunner`, `ListRunners`, `AuditQuery`, `AuditVerify` |
| `AuthService` | `WhoAmI`, `CreateAPIToken`, `ListAPITokens`, `RevokeAPIToken` (ADR 0021) |
| `MetricsService` | `ProcessMetrics` |

Conventions:
- Errors use Connect error codes with `ErrorDetail{reason, field, policyField, layer, message}`, one detail per problem found.
- Cursor-based pagination.
- Every state-changing RPC accepts an `Idempotency-Key` header. Keys are kept for `retention.idempotencyKeys` (default 7 days, ADR 0071); a retry after that is a new request.

---

## 25. CLI

Binary `bloomery`; a `blm` symlink is installed as a short alias.

```
bloomery dev [--demo]                # server + runner + embedded Postgres + UI, data in ./.bloomery; --demo applies the demo project for the UI
bloomery server   --config server.yaml
bloomery runner   --config runner.yaml
bloomery migrate  up|status
bloomery apply    -f <file|dir> [--prune] [--dry-run]
bloomery get      <kind> [name] [-o yaml|json]
bloomery policy   explain --project P [--workflow W] [--node N]
bloomery run      start <workflow> --project P --input k=v | -f inputs.yaml
bloomery run      get|list|cancel|watch|signal <runId> ...
bloomery run      artifact <runId> <artifactId>
bloomery inbox    list | approve <id> [-m ...] | reject <id> -m ...
bloomery evidence export <runId>
bloomery verify   <bundle.json> [--trust keys.json]
bloomery audit    verify
bloomery runner-token create --pool P
bloomery identity link <provider> --login L | list [--all] | unlink <provider> [--user U]
bloomery plugin   install oci://... | list
bloomery schema   export -o ./schemas
bloomery demo                        # creates a sample repo and pack, runs a full run with the mock harness
```

---

## 26. Repository layout

```
bloomery/
├── cmd/bloomery/                 # main: wires the subcommands (cobra)
├── proto/
│   ├── bloomery/v1/              # public API
│   └── bloomery/plugin/v1alpha1/ # protos for out-of-process plugins
├── gen/                       # code generated from proto (go + ts). Do not edit by hand
├── pkg/                       # PUBLIC, stable: for plugin authors
│   ├── plugin/{sandbox,data,harness,scm,gateway,signer,artifact,events,nodetype,action,verify,admission}/
│   ├── plugin/grpcadapter/    # interface <-> gRPC conversion
│   ├── pluginhost/            # resolves plugin names: builtin or out-of-process
│   ├── resource/              # public resource types (Go structs + schema)
│   ├── schema/                # compiles and checks JSON Schemas; no external $ref
│   ├── webhooksig/            # Bloomery-Signature for outbound and inbound webhooks (ADR 0057)
│   └── evidence/              # DSSE, in-toto, verify (usable standalone)
├── internal/                  # PRIVATE
│   ├── server/                # server bootstrap, HTTP mux, middleware
│   ├── api/                   # Connect handlers
│   ├── resource/              # store, admission, revisions
│   ├── engine/                # reconcile (pure), apply, worker, timers, sweeper
│   ├── policy/                # field registry, merge, explain, CEL rules
│   ├── expr/                  # CEL environment, ${{ }} templates
│   ├── authz/
│   ├── budget/
│   ├── audit/
│   ├── outbox/                # dispatcher, outbound webhooks
│   ├── retention/             # prunes old outbox rows, deliveries, idempotency keys (ADR 0071)
│   ├── runnerapi/             # lease, heartbeat, complete
│   ├── pluginhost/            # (moved to pkg/pluginhost: the runner uses it too)
│   ├── store/                 # pgx pool, sqlc queries, migrations (goose, embed)
│   └── devenv/                # embedded postgres for `bloomery dev`
├── runner/                    # runner daemon: client, pipeline, workspace, verify loop, egress proxy
├── plugins/                   # builtin plugins
│   ├── sandbox-process/  sandbox-docker/
│   ├── data-seed/
│   ├── harness-mock/  harness-claudecode/
│   ├── scm-local/  scm-gitlab/
│   ├── gateway-passthrough/  gateway-litellm/
│   ├── signer-file/  artifact-fs/  artifact-s3/  events-webhook/
├── conformance/               # test suite per interface
├── web/                       # React UI (make web → internal/webui/dist → embed)
├── examples/
│   ├── packs/speckit-lite/
│   ├── packs/consistent-delivery/   # feature by parallel agents: pack, rules, skill (ADR 0053)
│   ├── workflows/
│   └── demo-repo/             # small sample repo with tests, used by `bloomery demo` and e2e
├── test/e2e/
├── deploy/                    # docker-compose, Helm chart (v0.2)
├── docs/                      # this document (en/ canonical, vi/ translation), ADRs, guides
├── Makefile  buf.yaml  sqlc.yaml  go.mod
```

Dependency rules:
- `pkg/` does not import `internal/`.
- `plugins/` only imports `pkg/`.
- `internal/engine/reconcile*.go` imports nothing that does I/O.

---

## 27. Configuration and deployment profiles

### 27.1 Server

```yaml
# server.yaml
listen: ":8080"
publicURL: "https://bloomery.example.com"
database: {url: "postgres://...?pool_max_conns=30", directUrl: "postgres://..."}   # directUrl: for LISTEN when url is a transaction-mode pooler
artifactStore: {plugin: s3, config: {bucket: bloomery, endpoint: ...}}   # default: {plugin: fs, config: {dir: .bloomery/artifacts}}
scm:                                    # repo provider name → plugin config; default: {local: {}}
  local: {baseDir: /srv/git}
  # gitlab: {url: "https://gitlab.example.com", tokenEnv: GITLAB_TOKEN}   # M5
  # github: {appId: 123456}              # ADR 0028; key in GITHUB_APP_PRIVATE_KEY
  # bitbucket: {}                        # ADR 0061; access token in BITBUCKET_TOKEN
auth:
  usersFile: /etc/bloomery/users.yaml   # v0.1: static users + bearer tokens (ADR 0011)
  # disabled: true                      # local testing only; usersFile, oidc or disabled is required
  oidc: {issuer: "https://idp.example.com", clientId: bloomery, clientSecretEnv: BLOOMERY_OIDC_CLIENT_SECRET,
         redirectUrl: "https://bloomery.example.com/auth/callback", usernameClaim: preferred_username,   # ADR 0021
         groupsClaim: groups, groupsMaxAge: 24h}   # ADR 0043; unset groupsClaim reads no groups
  sessionTTL: 12h                       # default
  tokenLogin: false                     # default; `bloomery dev` turns it on
  scim: {tokenEnv: BLOOMERY_SCIM_TOKEN}   # ADR 0048; default: no SCIM endpoint
signer: {plugin: file, config: {path: /var/lib/bloomery/server.key}}   # default: {plugin: file, config: {path: .bloomery/server-key.pem, create: true}}
audit: {checkpointInterval: 1h}          # default 1h (DESIGN §20)
eventSinks:                              # default: none (DESIGN §21)
  - {name: ops, plugin: webhook, config: {url: "https://hooks.example.com/bloomery", secretEnv: BLOOMERY_WEBHOOK_SECRET}, types: ["dev.bloomery.budget.*", "dev.bloomery.run.*"]}
knowledge:                               # default: no connectors (ADR 0026); KnowledgeSource spec.connector names one
  connectors:
    docs: {plugin: git, config: {allowedURLs: ["https://git.example.com/docs/"], tokenEnv: KNOWLEDGE_GIT_TOKEN}}
    shared: {plugin: files, config: {roots: {handbook: /srv/knowledge/handbook}}}
skills:                                  # ADR 0076: the git and OCI hosts Skill spec.source may name; none: fetching is off
  sources:
    allowedHosts: [git.example.com, registry.example.com]
    credentials: {registry.example.com: {usernameEnv: SKILLS_REGISTRY_USER, passwordEnv: SKILLS_REGISTRY_TOKEN}}   # secret names, bound to a host
chat:                                    # default: none (ADR 0037); Project spec.chat.provider names one
  slack: {botTokenEnv: SLACK_BOT_TOKEN, signingSecretEnv: SLACK_SIGNING_SECRET}
  teams: {appID: "<bot app id>", tenantID: "<tenant id>", appPasswordEnv: TEAMS_APP_PASSWORD}   # ADR 0062
trackers:                                # default: none (ADR 0039); Project spec.tracker.provider names one
  jira: {url: "https://acme.atlassian.net", email: bot@acme.com, tokenEnv: JIRA_TOKEN, webhookSecretEnv: JIRA_WEBHOOK_SECRET}
events: {retryBase: 30s, retryMax: 1h, retryFor: 24h}   # defaults
retention: {events: 720h, idempotencyKeys: 168h}   # defaults (ADR 0071); negative keeps forever, positive at least 24h
telemetry: {otlpEndpoint: "http://otel-collector:4318"}   # default: off (DESIGN §22.1)
gateway: {plugin: litellm, config: {url: http://litellm.internal:4000, masterKeyEnv: LITELLM_MASTER_KEY}}   # default: passthrough (DESIGN §16)
engine: {workers: 8, pollInterval: 1s}
telemetry: {otlpEndpoint: "otel-collector:4317"}
plugins:                                 # out-of-process plugins by name (ADR 0023, 0024)
  my-scm: {path: /opt/bloomery/plugins/my-scm, env: [MY_SCM_TOKEN]}
  my-gw: {oci: oci://registry.example.com/plugins/my-gw, digest: "sha256:…", publicKeys: [/etc/bloomery/cosign.pub]}
pluginTrust: {publicKeys: [/etc/bloomery/cosign.pub], cacheDir: /var/lib/bloomery/plugins}   # PluginInstall resources; none loaded without keys
secrets:                                 # ADR 0038; names not listed under values come from the environment
  refresh: 5m                            # default; maxStale: 1h
  stores:
    vault: {plugin: vault, config: {address: "https://vault.internal:8200", auth: {kubernetes: {role: bloomery-server}}}}
    # mounted: {plugin: file, config: {dir: /var/run/secrets/bloomery}}   # Kubernetes secret volume, CSI driver, Vault Agent
    # aws: {plugin: aws-secretsmanager, config: {region: eu-west-1}}   # IRSA, EKS Pod Identity, instance role (ADR 0063)
    # gcp: {plugin: gcp-secretmanager, config: {project: acme-prod}}  # Application Default Credentials, GKE Workload Identity
  values:
    GITLAB_TOKEN: {store: vault, path: secret/data/bloomery/gitlab, key: token}
    BLOOMERY_WEBHOOK_SECRET: {store: vault, path: secret/data/bloomery/webhook, key: signing}
```

### 27.2 Runner

```yaml
# runner.yaml
server: "https://bloomery.example.com"
name: build-01                                         # default: hostname
credentialFile: /var/lib/bloomery-runner/credential    # written at registration
joinTokenFile: /etc/bloomery-runner/join-token          # or joinToken, or $BLOOMERY_JOIN_TOKEN; first start only
keyFile: /var/lib/bloomery-runner/runner.key            # Ed25519, created on first start
labels: [linux, java, maven]
capacity: 4
sandbox: {plugin: docker, config: {egressProxyBinary: /usr/local/bin/bloomery}}  # linux build; default: the runner's own binary on linux
egressNames: {gateway: "litellm.internal:4000", registry: "nexus.internal:443"}  # git defaults to the repository host
harnesses: [claude-code, mock]                          # builtins: mock, claude-code, codex, opencode, cli (§15.2)
harnessConfig: {claude-code: {command: [/usr/local/bin/claude]}}
harnessPlugins: {}                                      # name -> plugin when names share one, e.g. {codex: cli} (ADR 0030)
providerKey: {env: ANTHROPIC_API_KEY}                   # passthrough gateway only: the variable holding the provider key (§16.1)
cacheDir: /var/cache/bloomery                           # repository mirrors, record of built templates
cacheRetention: 720h                                    # default (ADR 0081): unused mirrors and built templates are removed; negative keeps them, positive at least 24h
workDir: /var/lib/bloomery-runner/work                  # task workspaces
plugins: {echo: {path: /opt/bloomery/plugins/sandbox-echo, env: []}}  # out-of-process plugins, then e.g. sandbox: {plugin: echo}
secrets:                                                # as in server.yaml (ADR 0038): providerKey.env, mcpServers headersFromEnv, plugin env
  stores: {vault: {plugin: vault, config: {address: "https://vault.internal:8200", auth: {appRole: {roleId: build-01, secretIdEnv: VAULT_SECRET_ID}}}}}
  values: {ANTHROPIC_API_KEY: {store: vault, path: secret/data/runners/anthropic, key: apiKey}}
```

The runner refuses to start when `keyFile` or `credentialFile` lies under `workDir` or `cacheDir`, and refuses to create a sandbox whose mounts would contain either (symlinks resolved). Pools are implicit in v0.1 (`default`).

### 27.3 Profiles

| Profile | Components | For |
|---|---|---|
| `dev` | `bloomery dev`: embedded Postgres, process sandbox (or docker if available), mock + claude-code harnesses, local scm, file signer | Experimentation, plugin development |
| `compose` | docker-compose: Postgres, server, 1 docker runner, LiteLLM, MinIO | Team PoC |

As built (M9): `deploy/compose/` (one image from the root `Dockerfile`, UI embedded). One-shot services create the users file (`bloomery users init`), migrate, and make the runner's join token; `bloomery dev seed` applies the demo project. Artifacts go to MinIO through the `s3` store and model keys through LiteLLM. The runner uses the process sandbox inside its own container by default; the docker sandbox needs the Docker socket and a workspace bind-mounted at the same host path.
| `production` | HA Postgres (external), ≥2 servers behind a load balancer, runner pools on VMs or K8s, LiteLLM, S3, OIDC, OTel | Enterprise |

---

## 28. Threat model

| Threat | Scenario | Mitigation |
|---|---|---|
| Prompt injection leading to exfiltration | Repo or issue content steers the agent into sending source code out | Egress blocked by default + allowlist, the gateway is the only LLM exit, prompts logged at the gateway |
| Sandbox escape | Kernel vulnerability | Policy-driven `minIsolation`, microVMs recommended for sensitive repos |
| Agent forges evidence | Agent edits the report or reads the signing key | Keys live in the runner daemon outside the sandbox, reports are produced by the runner, checks are runner-driven, independent CI |
| Agent edits tests to "pass" | Modifies or deletes tests | `protectedPaths`, independent CI, human reviewers |
| Agent commits a credential | Writes a key into code or config that is pushed and stays in history | Secret scan of every change before push (ADR 0032) |
| Agent reads a committed credential | A secret already in the repository is sent to the model provider and usable through allowed egress | Scan of the checkout before the agent starts; `scan.onBaseSecret: fail` keeps agents away (ADR 0054) |
| SCM credential leak | Agent reads the token | Short-lived token, scoped to one repo, push restricted to the run's branch prefix (if the SCM supports it), revoked when its lease ends (GitLab project tokens, GitHub App tokens; ADR 0070) |
| Runner compromise | Attacker uses the runner's credential | Credential bound to an Ed25519 key, revocable, server checks lease and digest |
| Runaway cost | Agent loops | Capped virtual keys at the gateway, `maxTurns`, `maxFixRounds`, `maxVisits` |
| Privilege escalation through configuration | A project loosens policy | Admission rejects `mandatory` violations, every apply is audited |
| Malicious plugin | Community plugin contains malicious code | Digest pinning, signature checks against trust policy, plugins run in separate processes |
| Audit history tampering | Erasing traces | Hash chain + signed checkpoints + no UPDATE/DELETE permission + export to WORM |
| Forged webhooks | Triggering fake signals | Per-provider signature or token verification, per-project secret for the generic CI webhook (ADR 0057), replay protection |

As reviewed (M9): `docs/security-review.md` maps every row to the tests that check it, and lists the gaps.

---

## 29. Testing strategy

| Layer | Content | Tools |
|---|---|---|
| Unit | Policy merge (table tests and golden files), CEL, DSSE/PAE (against the spec's test vectors), hash chain | `go test` |
| Reconciler | Table (state, event) → expected Decision. Property tests: every valid event sequence ends in a terminal state without duplicate nodes | `go test`, `pgregory.net/rapid` |
| Store/Engine | Embedded Postgres: concurrency (N workers), crash mid-Apply, lease expiry | Embedded Postgres |
| Runner | Pipeline with `process` sandbox + `mock` harness + `local` scm | |
| Conformance | Every plugin interface | `conformance/` |
| E2E | `bloomery demo`: sample workflow goes through agent → gate → human approve → foreach over 2 stories (story 1 fails verify on the first attempt, fixed in round 1) → integrate → script → signal → local MR. Then `bloomery verify` and `bloomery audit verify` must both pass | `test/e2e` |
| Chaos | Randomly kill the server during e2e; the final result must be identical to an unkilled run | e2e + flag |
| Docker | Docker sandbox and egress (hosts outside the allowlist are blocked) | `testcontainers-go`, only when Docker is available |

As built (M7): `bloomery demo` runs the E2E flow above (`examples/workflows/demo.yaml`: design → check → review → `stories` foreach over 2 stories, story 0 fixed in verify round 1 → integrate → test → `ci` wait, signaled by the demo as a CI pipeline would → open-mr), then checks the evidence bundle offline and the audit chain, and waits for the verification comment on the merge request. The chaos test (`TestChaosServerKills`, `make test-chaos`) runs the server as a subprocess, SIGKILLs and restarts it at random moments (at most `BLOOMERY_CHAOS_KILLS`, seed `BLOOMERY_CHAOS_SEED`), and compares the outcome with an unkilled run: run and node statuses, the run branch tree, task commits, merge requests and their comment, evidence counts and validity, and the audit chain. It found that the runner failed a task when an artifact upload met a restarting server; server calls that fail with a transient code are now retried.

---

## 30. v0.1 scope and out of scope

**In v0.1:**
- All of sections 6–12 and 15–24 at the level marked "v0.1".
- `process` and `docker` sandboxes. `none` and `seed` data.
- `mock` and `claude-code` harnesses. `local` and `gitlab` SCMs.
- `passthrough` and `litellm` gateways. `file` signer. `fs` and `s3` artifact stores. Webhooks.
- Minimal UI: run list, run detail (node graph and states, logs, artifacts), inbox, evidence, runners, metrics.
- OIDC, docker-compose.

**Out of v0.1 (v0.2+):** subflow, microVM sandbox (Kata), `branch`/`sharedReadOnly` data, Windows runners, GitHub SCM, Codex/goose harnesses, Sigstore/KMS signers, 3-way merge on pack upgrade, OpenFGA/Cedar, Helm chart, A2A, skill and MCP registry with approval and the Skills catalog UI (ADR 0025), knowledge sources (ADR 0026), runner self-update (canary/rollback), `agentFix` on conflicts.

---

## 31. ADR list

Recorded in `docs/adr/NNNN-<name>.md` using the template: Context, Decision, Consequences, Alternatives considered. ADRs are written in English only.

| # | Decision |
|---|---|
| 0001 | Go for the core, a single binary |
| 0002 | Reconciler engine on Postgres, no Temporal in v0.1 |
| 0003 | Connect RPC for the API and runner protocol |
| 0004 | Two-part policy (mandatory/defaults) with per-field merge operators. Violations rejected at admission |
| 0005 | CEL for all expressions |
| 0006 | DSSE + in-toto Statement v1 for evidence. Signing keys always outside the sandbox |
| 0007 | Plugins: builtin + go-plugin gRPC + container step. Distributed via signed OCI |
| 0008 | Use Agent Skills, MCP and AGENTS.md instead of custom formats |
| 0009 | Embedded Postgres for dev instead of SQLite (single dialect) |
| 0010 | Wakeup claim, run locks and rescheduling for the engine |
| 0011 | Static users file and scoped RBAC in v0.1 |
| 0012 | Runner protocol and run workspace: JobSpec from the snapshot, lease ids, no duplicate commits |
| 0013 | Verification loop: checks after the agent, fix rounds, protected paths |
| 0014 | Claude Code harness |
| 0015 | Docker sandbox |
| 0016 | Egress proxy sidecar: egress blocked by default, allowlist from the JobSpec |
| 0017 | Sandbox template builds |
| 0018 | Seed data provider |
| 0019 | Budgets, the model gateway and events |
| 0020 | Foreach and sequential integration |
| 0021 | OIDC, sessions and API tokens |
| 0022 | Process metrics |
| 0023 | Out-of-process plugins |
| 0024 | Plugin distribution: OCI artifacts signed with cosign |
| 0025 | Skill and MCP registry: review, risk tiers, pinning, MCP gateway |
| 0026 | Knowledge sources |
| 0027 | Review of McpServer changes |
| 0028 | GitHub SCM provider |
| 0029 | Issue triggers and SCM identity links |
| 0030 | Declarative `cli` harness |
| 0031 | Workflows shipped in packs |
| 0032 | Scanning task changes for secrets before they are pushed |
| 0033 | Redacting secrets from task logs and verify reports |
| 0034 | Documentation site built from docs/ in place |
| 0035 | CI results for the run's own commit |
| 0036 | Scheduled runs |
| 0037 | Approvals in chat |
| 0038 | Secret stores |
| 0039 | Issue trackers |
| 0040 | Protected paths from policy, with review instead of failure |
| 0041 | Runs started from untrusted content |
| 0042 | Runner pools and placement |
| 0043 | Roles from identity provider groups |
| 0044 | Subflows |
| 0045 | Verify the integrated branch |
| 0046 | Changed files from the trusted side |
| 0047 | An agent resolves integrate conflicts |
| 0048 | SCIM provisioning |

---

## 32. Glossary

| Term | Meaning |
|---|---|
| Run | One execution of a workflow |
| NodeInstance | One activation of a node within a run |
| Task | A unit of work sent to a runner |
| Visit | How many times a node has been re-entered by a loop |
| Snapshot | The configuration set frozen at run creation |
| Harness | Adapter layer that drives a specific agent CLI |
| Mandatory / Defaults | The policy part that is enforced (tighten only) and the part that is default (overridable) |
| Pack | A versioned methodology bundle |
| Attestation | Signed evidence per in-toto/DSSE |
| Egress allowlist | List of network destinations a sandbox may connect to |
