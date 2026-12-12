# 0052 — Lessons every run sees

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0026 lets agents propose lessons that a person approves, and a
`lessons` KnowledgeSource serves the approved ones. An agent only reads
them, though, if its node pins a query whose words happen to match
(`context.knowledge`, full-text search without stemming) or if it
searches on demand. The lesson a person approved after the last mistake
(the ledger is append-only, run the seed after migrating) is exactly
what the next agent should read without having to guess the words.
Agents working in parallel on stories of one feature drift apart for the
same reason: what one run learnt does not reach the next.

Retrieval is the wrong tool for a small, curated set that applies to
every task. Agent tools that keep project rules use the opposite model:
a rules or memory file read in full at the start of every session (for
example [Claude Code memory](https://code.claude.com/docs/en/memory)
and [AGENTS.md](https://agents.md/)), kept short by
the people who maintain it.

## Decision

1. **All queries.** A `context.knowledge` entry may set `all: true` with
   `sources` instead of `query` (no `k`). The server then returns every
   document of those sources the project may read: source by source in
   the order listed, newest document first, whole documents (their chunks
   in order), up to 32 KiB of text per query. A document that does not
   fit is left out and counted; a smaller older one may still fit.
   Permissions and policy are those of any pinned query: the run's
   principal, the project's and the task's frozen policy,
   `knowledge.allowedSources` checked when the task is created. The
   runner writes them to `.bloomery/knowledge.md` under "Every document
   of …", notes how many were left out (also in the task log), and the
   attestation lists every document read with its version and digest, as
   for search results.
2. **Policy `knowledge.required`** (string list, `superset`): every agent
   task in scope gets an all query over these sources, before the node's
   own queries, whether or not the node declares a context. An
   organization or unit names its lessons sources once and every run
   below sees the approved lessons; a source the task's policy may not
   read fails the node when its task is created, and one the project
   cannot see fails the task when the runner fetches it.

## Alternatives

- **Default `context.knowledge` on the Workflow or Pack** (the backlog's
  first plan). It reaches only the workflows that carry it, and a project
  can define its own workflow without it. Policy already says what every
  run below a scope must have (`skills.required`), so the same mechanism
  serves lessons and cannot be dropped by a project.
- **Only lessons sources may be read whole.** The limit in bytes already
  bounds what an all query costs, and other short sources (a glossary, a
  team's conventions) benefit the same way.
- **Proposed checks in lessons.** A lesson that can be enforced belongs
  in the project's checks or the pack's check rules (ADR 0050). Turning a
  lesson into a check is left for later; it must go through the usual
  review of those files, never be applied automatically.

## Consequences

- Every agent task under the policy pays for up to 32 KiB of extra
  context. Keep lessons short and withdraw outdated ones
  (`bloomery lesson reject`); the task log says when some were left out.
- Which lessons an agent read is part of its attestation, so a reviewer
  can see what it was told.
- `KnowledgeQuery.query` is no longer required in the schema; admission
  requires exactly one of `query` and `all`.
