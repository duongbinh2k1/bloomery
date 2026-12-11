# 0027. Review of McpServer changes

- Status: accepted
- Date: 2026-12-12
- Milestone: v0.2

## Context

ADR 0025 makes a Skill's bundle usable only once an owner other than its
pusher and author approves it. An `McpServer` reaches further than most
skills: it hands the agent tools that act on outside systems (tickets,
databases, deploys). Yet anyone who may apply resources at its scope can
point it at another URL, swap its command or change its tool pins, and the
next run uses the change. Tool pins (ADR 0025 step C) protect against the
server changing under a reviewed spec; nothing protects against the spec
itself changing.

## Decision

Treat an McpServer like a skill bundle: what runs is pinned by digest and
approved by someone other than the person who changed it.

- **What is approved:** the spec digest, `sha256(JCS(spec))` with `owners`
  and `description` left out, so editing who reviews or the prose does not
  ask for a new review. A change to `transport`, `url`, `command` or
  `toolPins` gives a new digest.
- **Who approves:** `spec.owners` (users, `unit:<path>`, `project:<name>`,
  as for skills), or with none listed, someone who may apply resources at
  the McpServer's scope. The approver may not be the author of the current
  revision. Approvals are stored per `(scope, name, digest)`, so going back
  to an approved spec needs no new review.
- **Where it is enforced:** when a run starts, every McpServer its agent
  profiles use must have its current digest approved; otherwise the run is
  refused with the command that approves it. Runs already started keep the
  spec frozen in their snapshot.
- **No exemption:** unlike tier 0 skills at project scope, every McpServer
  gives the agent network-reaching tools, so each needs a review.
- **Surfaces:** `ApproveMcpServer` and `ListMcpServers` RPCs with the same
  `can_approve` computation as skills; `bloomery mcp approve` and
  `bloomery mcp list`; McpServers waiting on the caller appear in the
  Inbox. An approval is audited (`mcp.approve`) and emits
  `dev.bloomery.mcp.approved` in the same transaction.

## Consequences

- Existing McpServers stop working for new runs until approved once. This
  is acceptable before v0.2 and is called out in the changelog.
- Two people are needed to change an MCP server, as for skills.
- Owners can be changed without a review. Separation of duties still
  holds: whoever wrote the current revision cannot approve it, so naming
  oneself an owner gains nothing.

## Alternatives considered

- **Approve per generation.** Rejected: editing the description or owners
  would demand a new review, and reverting to a reviewed spec would too.
- **A policy switch to require review.** Rejected for now: the skill
  registry has no such switch, and an unreviewed MCP server is the riskier
  of the two.
- **Review through a workflow run.** Rejected: configuration review is not
  a delivery workflow, and the Inbox already serves skill reviews.
