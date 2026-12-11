# 0026. Knowledge sources: permission-aware retrieval for agents

- Status: proposed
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
metadata: {name: payments-wiki, scope: unit/fintech/payments}
spec:
  connector: confluence            # plugin name; builtin: git, files
  config: {space: PAY, baseUrl: https://wiki.internal}
  credentialsRef: confluence-reader  # secret provider reference
  sync: {every: 1h}
  acl: source                      # source = mirror per-document ACLs; scope = everyone who can see the scope
  classification: internal         # public | internal | confidential | restricted
```

**Plugin interface `pkg/plugin/knowledge`** (DESIGN §23):

- `Connector.Sync(ctx, cursor) → documents {id, version, uri, title, text, acl principals, deleted}`
  pulls changes incrementally. Builtin connectors: `git` (Markdown in a
  repository, for docs-as-code and ADRs) and `files`.
- `Index` stores chunks and searches. Builtin `postgres` index: chunks in
  Postgres with full-text search, plus vector search with pgvector when
  the extension is present (hybrid ranking); without it, full-text only.
  Embeddings are computed through the model gateway, so `models.allowed`
  and budgets apply. External indexes (OpenSearch, Azure AI Search…) are
  plugins.

**Authorization at query time.** A query carries the principal (the user
who triggered the run, or the service account for scheduled runs) and the
project. Results are filtered by: scope visibility of the source,
`knowledge.allowedSources` policy, the chunk's mirrored ACL against the
principal's identities and groups (from OIDC), and
`knowledge.maxClassification` against what the run's model may receive.
Filtering happens in the index query, not after ranking, so hidden
documents never influence results. ACL changes take effect at the next
sync; the sync interval is the documented revocation bound and
`restricted` sources should use short intervals.

**Two ways for an agent to get knowledge.**

1. **Pinned context** (deterministic): a node declares
   `context.knowledge: [{query: "${{ inputs.feature }}", sources: [...], k: 8}]`.
   The server resolves it when it creates the task; passages are written
   as a task input artifact and their ids and versions are frozen in the
   JobSpec.
2. **On-demand search**: the runner's MCP gateway (ADR 0025) exposes a
   builtin `bloomery-knowledge` server with `search` and `get` tools. The
   runner forwards calls to `KnowledgeService.Search` with its lease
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

## Consequences

- Enterprises get retrieval without new mandatory infrastructure, and
  with an audit trail of what each agent read.
- Classification ties knowledge to model choice: confidential documents
  can be limited to self-hosted models.
- The server stores document text (chunks). Backups and retention now
  cover it, and connector credentials go through a secret provider, which
  is itself new work (BACKLOG).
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
