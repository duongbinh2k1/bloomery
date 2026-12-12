# 0026. Knowledge sources: permission-aware retrieval for agents

- Status: accepted (2026-12-12; steps A to D built, see "Steps")
- Date: 2026-12-11
- Milestone: v0.2

## Context

Agents need company knowledge beyond the repository: architecture
decisions, domain rules, runbooks, past incidents, tickets. Enterprises
keep it in four forms, and each needs different handling:

| Form | Example | Fit in Bloomery |
|---|---|---|
| Procedures | API standard, review checklist | `Skill` (ADR 0025): versioned, frozen per run |
| Reference documents | wiki, specs, ADRs, postmortems | **missing** |
| Live systems | issue tracker, CMDB, databases | `McpServer` through the runner gateway (ADR 0025) |
| Lessons from past runs | "this module needs X before Y" | **missing** |

The consensus for enterprise retrieval: authorization is enforced at query
time with the end user's identity, never with a tenant-wide service
account; every chunk carries its source document id, version and ACL;
the model is not a policy enforcement point; revocation lag is a stated
service level; agents and MCP tools are the usual bypass path. Retrieved
text is also untrusted input (prompt injection).

Bloomery adds two constraints of its own: production needs only Postgres
(G2), and every result must be explainable from signed evidence (G6).

## Decision

**`KnowledgeSource` resource** (scope org, unit or project; visibility
follows the Unit tree as for skills):

```yaml
kind: KnowledgeSource
metadata: {name: payments-docs, scope: unit/fintech/payments}
spec:
  connector: docs                  # a connector configured on the server
  config: {url: https://git.internal/pay/handbook.git, ref: main, paths: ["**/*.md"]}
  sync: {every: 1h}
  classification: internal         # public | internal | confidential | restricted
  sharedWith: [unit/fintech/risk]  # as for skills
```

Connectors are configured by the operator in server.yaml
(`knowledge.connectors: {docs: {plugin: git, config: {allowedURLs, tokenEnv}}}`),
not in the resource. The server-side config holds what needs trust: the
credentials (named secrets, ADR 0038) and the limits a source must stay
within (URL prefixes for `git`, named root directories for `files`). A
resource only picks what to read inside those limits, so a project member
who may apply a KnowledgeSource cannot point the server at an arbitrary
host or file, or borrow credentials meant for another system. The
connector validates a source's config at admission.

**Plugin interface `pkg/plugin/knowledge`** (DESIGN §23):

- `Connector.Validate(source config)` and
  `Connector.Sync(ctx, source config, cursor) → {documents {id, version, uri, title, text}, deleted ids, cursor, complete}`.
  A complete result lists every document, so the server drops the rest;
  otherwise it is a change set since the cursor. Builtin connectors: `git`
  (Markdown in a repository, for docs-as-code and ADRs) and `files`.
- The index is built in: chunks in Postgres with full-text search
  (`simple` configuration, so any language works but words are not
  stemmed). Vector search with pgvector (embeddings through the model
  gateway, so `models.allowed` and budgets apply) and external indexes
  (OpenSearch, Azure AI Search…) come later behind an `Index` interface,
  defined once a second implementation exists.

**Authorization at query time.** A query carries the principal (the user
who triggered the run, or the service account for scheduled runs) and the
project; the principal must be allowed to start runs there. Results are
filtered by: scope visibility of the source (and `sharedWith`),
`knowledge.allowedSources` policy, `knowledge.maxClassification` against
what the project may receive and, later, the chunk's mirrored ACL against
the principal's identities and groups (needs groups from OIDC; until then
every source behaves as `acl: scope`, readable by whoever sees its scope).
Filtering happens in the index query, not after ranking, so hidden
documents never influence results. ACL changes take effect at the next
sync; the sync interval is the documented revocation bound and
`restricted` sources should use short intervals.

**Two ways for an agent to get knowledge.**

1. **Pinned context**: a node declares
   `context.knowledge: [{query: "${{ inputs.feature }}", sources: [...], k: 8}]`.
   The JobSpec freezes the rendered queries; the runner resolves them
   through `KnowledgeService.SearchKnowledge` with its lease credential before the
   agent starts and writes the passages into the workspace. (The first
   draft resolved them on the server when it created the task, but the
   JobSpec is built by the reconciler, which does no I/O, and a search
   inside the engine's transaction would hold the run's lock during a
   call to the index.) A retried task may see newer passages; each
   attempt records what it read.
2. **On-demand search**: the runner's MCP gateway (ADR 0025) exposes a
   builtin `bloomery-knowledge` server with `search` and `get` tools. The
   runner forwards calls to `KnowledgeService.SearchKnowledge` with its lease
   credential; the server applies the same authorization.

Either way, every passage returned (source, document id, version digest)
is recorded and listed in the task attestation as resolved dependencies,
so a reviewer can see what the agent read. Passages are wrapped as quoted,
untrusted context with their source; they never become instructions.

**Lessons, always reviewed.** An agent node may output
`lessons: [{title, body, appliesTo}]`. Each becomes an inbox item for the
owners of the target scope. Approved lessons are stored in a builtin
`lessons` source at that scope (or opened as a merge request against a
skill's repository). Nothing an agent writes reaches shared knowledge
without a person approving it.

**Policy fields:** `knowledge.allowedSources` (subset),
`knowledge.maxClassification` (ceiling), `knowledge.requirePinned`
(stickyTrue: forbid on-demand search in sensitive projects).

## Steps

- **A (built):** the `KnowledgeSource` kind, `pkg/plugin/knowledge` with
  `git` and `files`, server-side connector config, the Postgres
  full-text index, a sync loop in every server (sources claimed with
  `SKIP LOCKED` and a lease; a new spec generation forces a full sync),
  `KnowledgeService` (`SearchKnowledge`, `ListKnowledgeSources`, `SyncKnowledgeSource`) with
  `bloomery knowledge search|list|sync`, and the policy fields
  `knowledge.allowedSources` and `knowledge.maxClassification`.
- **B (built):** `context.knowledge` on agent nodes (at most 5 queries,
  `k` up to 20), rendered and frozen in the JobSpec; the runner's
  `FetchKnowledge` call (lease-authenticated, like `FetchSkillBundle`)
  runs only those queries, as the run's principal, under both the
  project's current policy and the task's frozen policy; passages go to
  `.bloomery/knowledge.md` as quoted text (never committed), and the
  documents read are listed in the task attestation (`knowledge`).
- **C (built):** `context.knowledgeSearch: {sources, maxCalls}` on agent
  nodes; the runner serves `bloomery-knowledge` (`search`, `get`) inside
  its MCP gateway and forwards each call with its lease
  (`SearchKnowledgeForTask`, `GetKnowledgeDocument`); the server answers
  only for tasks whose JobSpec declares the search, within its sources;
  `knowledge.requirePinned` fails such nodes at task creation and is
  checked again on every call. The node declares on-demand search rather
  than the agent profile listing a reserved MCP server: what a project
  may read is a property of the workflow step, and the policy check stays
  in the reconciler.
- **D (built):** `lessons: {max, appliesTo}` on agent nodes; the agent
  writes `.bloomery/lessons.json`, which the runner checks, always
  secret-scans and never commits, and sends with `CompleteTask`; the
  server records them as pending in the completion transaction (only for
  a succeeded task) with an absolute scope. Deciders are whoever may
  apply resources at that scope, and for a lesson shared beyond its
  project not the run's principal; rejecting an approved lesson withdraws
  it. As built, approved lessons are served by `KnowledgeSource`s with
  the builtin connector `lessons` at their scope rather than by an
  implicit source: an organization opts in where it wants lessons, and
  sharing, classification, policy and attestation need nothing new.
  The node declares what it may propose, as with on-demand search, so the
  limits are frozen in the JobSpec. Not built: opening a merge request
  against a skill's repository, and signing lessons in the task
  attestation (the server records their task and run).
- Later: per-document ACLs, pgvector, more connectors (Confluence).

## Consequences

- Enterprises get retrieval without new mandatory infrastructure, and
  with an audit trail of what each agent read.
- Classification ties knowledge to model choice: confidential documents
  can be limited to self-hosted models.
- The server stores document text (chunks). Backups and retention now
  cover it; connector credentials are named secrets (ADR 0038).
- ACL mirroring is only as good as each connector; connectors that cannot
  read ACLs must use `acl: scope`.
- Embedded dev Postgres lacks pgvector, so dev gets full-text search
  only unless the extension is installed.

## Alternatives considered

- **Only MCP servers in front of each system.** Simple, and kept for live
  systems, but gives no ranking across sources, no record of what was
  read, and usually runs with a service account that sees everything.
- **Require an external vector database.** Rejected by G2; available as
  an index plugin.
- **Put retrieved documents in skills.** Skills are procedures loaded in
  full; documents change often and need per-user ACLs.
- **Let agents write to shared knowledge directly.** Rejected: one bad
  run would contaminate every later run.
