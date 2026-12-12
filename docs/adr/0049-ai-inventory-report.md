# 0049 — AI inventory report

- Status: Accepted
- Date: 2026-12-12

## Context

Organizations keep registers of the AI they use: the EU AI Act asks
deployers to know which systems they run, and DORA's register of
information (Commission Implementing Regulation (EU) 2024/2956) lists ICT
third-party providers and the services they supply. AI bill-of-materials
formats (CycloneDX ML-BOM, SPDX 3 AI) describe the same facts per system:
which models, from which provider, with which components.

Bloomery already records most of this, signed, per task (DESIGN §19.1):
the harness and its version, the model, the Skills installed by digest,
the knowledge read and the MCP tool calls. What is missing:

- The model's **provider**. A model name is an alias the gateway routes;
  only the gateway knows which provider serves it (LiteLLM's
  `/model_group/info` lists the providers of a model group).
- The **MCP server's spec digest**. The attestation counts calls by
  server name, but an McpServer is approved by the digest of its spec
  (ADR 0027), and the name can point at a different spec next week.
- A report that gathers these over a period.

## Decision

1. `gateway.Key` gains `Providers []string`: the providers the gateway
   routes the key's model to, sorted, empty when it does not know. The
   LiteLLM gateway reads them from `GET /model_group/info?model_group=…`
   when the key is for one model; passthrough reports none. The server
   hands them to the runner with the lease (`LeaseTaskResponse.
   model_providers`) and the runner signs them into the task predicate
   as `modelProviders`, next to `model`.
2. The JobSpec's `agent.mcpServers[]` entries carry the spec `digest`
   from the run snapshot, and the task predicate lists the MCP servers
   the agent was given as `mcpServers: [{name, digest}]`, like `skills`.
3. `MetricsService.AIInventory(project, since, until)` aggregates the task
   attestations created in `[since, until)` into rows of
   `(project, kind, name, version, providers)` with the number of tasks
   and runs and the first and last use. Kinds are `harness` (version:
   harness version), `model` (providers), `skill` and `mcp` (version:
   digest). Skill and MCP rows carry the approvals of that digest (scope,
   who, when) from `skill_approvals` and `mcp_server_approvals`.
   Authorization is that of the process metrics: a project needs read
   access to it, the whole organization needs org-admin.
4. `bloomery report inventory --since --until [--project] -o table|csv|json`
   prints it. CSV has one row per item and approval, for spreadsheets
   and register tools.

The report reads the signed statements, not mutable tables: what it
lists is what the runners attested. It decodes the DSSE payload in SQL
so a long period is aggregated in the database; an index on
`(predicate_type, created_at)` keeps that to the period's rows.

## Consequences

- Providers and MCP digests appear for tasks run after this change;
  older tasks show a model without providers and no MCP rows.
- A gateway that cannot tell the provider (passthrough, a LiteLLM model
  group it does not know) leaves `providers` empty instead of guessing
  from the model name.
- A provider lookup that fails fails the key issue, and the lease is
  retried: the evidence is not silently incomplete.
- `gateway.Key` and the task predicate change, so DESIGN §16.1 (gateway),
  §12 (JobSpec), §19.2 (task statement) and §22.2 (the report) and the
  gateway conformance test, which now checks the providers over gRPC too,
  change with them.
