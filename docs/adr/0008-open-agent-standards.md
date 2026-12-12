# 0008 — Agent Skills, MCP and AGENTS.md instead of custom formats

- Status: Accepted
- Date: 2026-12-11

## Context
Agents need instructions (how this organization works), tools (issue
trackers, wikis, internal APIs) and per-repository guidance. Each agent
vendor once had its own format for these. A custom Bloomery format would
lock users in and would have to be translated for every harness.

This number was reserved in DESIGN §31 when the design was written. The
decision held from the start; this record was written later, after
ADR 0025 recorded how skills and MCP servers are governed.

## Decision
Use the open formats as they are (DESIGN G4):

- **Agent Skills** (a folder with `SKILL.md`) for reusable instructions
  and scripts. Bloomery stores, reviews and pins them by digest; the
  harness installs them where the agent looks for skills (ADR 0025).
- **MCP** for tools. `McpServer` resources name the servers; the runner's
  MCP gateway fronts remote ones with credentials and tool pins
  (ADR 0025, step C).
- **AGENTS.md** in the repository for project guidance. It travels with the
  code and is in the agent's workspace; Bloomery does not copy or rewrite
  it. Whether the agent reads it depends on the agent: Bloomery does not
  yet pass it to agents that look for another file (Claude Code reads
  `CLAUDE.md`). That is open work in `docs/BACKLOG.md`. (Done for
  Claude Code in ADR 0055.)

Bloomery adds governance around these formats (review, risk tiers,
policy, evidence), never a new format.

## Consequences
- Skills and MCP servers written for other agents can be used as they
  are, as long as the harness supports them. Today only the Claude Code
  harness installs skills and MCP configuration.
- A harness plugin maps the formats to its agent (for Claude Code: skills
  in its config directory, `--mcp-config`). A harness without skill or MCP
  support says so in `harness.Info`.
- When a format changes upstream, Bloomery follows it rather than
  versioning its own.

## Alternatives considered
The design did not record the alternatives; these are the reasons as
understood when this record was written.

- **A Bloomery prompt and tool format:** full control, but every user would
  have to rewrite what they already have, and every harness would need a
  translator.
- **Copying skills into the repository:** no review, no pinning, and the
  same skill drifts between repositories.
