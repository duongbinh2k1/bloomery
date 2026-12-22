# 0074 — First-class Codex and OpenCode harnesses

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0030 (declarative `cli` harness), ADR 0072, DESIGN §15

## Context

The `cli` harness runs Codex and OpenCode from profiles (ADR 0030),
checked against the real CLIs in ADR 0072. What a profile cannot express
was left open: a tool allowlist mapped from policy (nodes that set
`allowedTools` are refused), the node's `outputsSchema`, Codex's model
metadata for gateway models, and cost (Codex reports none; OpenCode
prices only models it knows). Running Codex 0.177.4 and OpenCode 1.19.6
behind LiteLLM showed what each CLI offers:

- **Codex** has no allowlist flag, and its own sandbox cannot start in an
  unprivileged container (ADR 0072). It runs **PreToolUse hooks** from
  `CODEX_HOME/hooks.json` with Claude Code's payload: `tool_name` is
  `Bash` for every shell command, `apply_patch` for edits,
  `mcp__<server>__<tool>` for MCP; a hook that exits 2 blocks the call and
  the model is told why. `--dangerously-bypass-hook-trust` runs a hook
  that was not reviewed in its UI. Per MCP server, `enabled_tools`
  restricts the tools. `--output-schema <file>` holds the final answer to
  a JSON Schema (it worked through LiteLLM to DeepSeek). A custom
  provider (`model_providers.<id>` with `env_key`, `wire_api =
  "responses"`, `supports_websockets = false`) takes the key from the
  environment and stops the five WebSocket reconnects LiteLLM caused.
  `developer_instructions` carries a system prompt. Model metadata comes
  from a catalog (`model_catalog_json`) whose entries need Codex's
  model-specific base instructions, so a harness cannot write one for a
  model it does not know; `model_context_window` and
  `model_auto_compact_token_limit` set what matters most. Codex's usage
  events have tokens and no cost.
- **OpenCode** decides every tool call from its `permission` setting:
  ordered rules per permission (`read`, `edit`, `bash`, ...), command
  patterns for `bash`, the last match winning. It splits a shell line into
  commands, so `python3 x && touch y` is denied under `python3 *`. A
  provider model takes `limit` and `cost`, and OpenCode then prices each
  step itself. `instructions` adds files to the system prompt, and an
  agent's `steps` bounds its iterations. It has no structured-output flag.

## Decision

1. **Two builtin harnesses**, `codex` (`plugins/harness-codex`) and
   `opencode` (`plugins/harness-opencode`), implementing `harness.Harness`
   as `claude-code` does: `Prepare` keeps the settings in memory per
   sandbox and writes only files without secrets under the state
   directory; the gateway key reaches the CLI in the environment
   (`BLOOMERY_GATEWAY_KEY`, read by Codex's `env_key` and OpenCode's
   `{env:...}`); the configuration is written again before every run, so
   what an agent changed there in an earlier round is undone.
2. **Allowed tools are enforced or refused, in `Prepare`.** Policies keep
   naming tools as Claude Code does; each harness maps them (shared
   parsing in `pkg/plugin/harness/harnesskit`):
   - `codex`: one hook blocks every tool that is not allowed (`Bash` →
     `Bash`; `Edit`, `Write`, `MultiEdit` → `apply_patch`; `Read` →
     `view_image`; `WebSearch` → `web_search`, otherwise web search is
     off; `TodoWrite` → `update_plan`; `mcp__s` and `mcp__s__t` → those
     names, and `enabled_tools`). `Glob`, `Grep`, `LS`, `WebFetch` and
     `Skill` allow no tool of their own (Codex reads and searches through
     its shell). A pattern, such as `Bash(mvn *)`, is refused: Codex has
     no command allowlist, and a hook that matched command strings would
     be bypassed by `mvn x; curl y`. The hook needs only `sh` and `sed`.
   - `opencode`: `permission` with `"*": "deny"` first, then every known
     permission set explicitly to allow or deny (so a repository's own
     `opencode.json`, merged before the harness's inline configuration,
     cannot allow one), `Bash(p)` as a bash command pattern, MCP entries
     as `<server>_<tool>` rules. Patterns on other tools are refused.
   An unknown tool name is refused by both.
3. **`harness.Config.OutputsSchema`** carries the node's `outputsSchema`
   to every harness (an additive field, `outputs_schema_json` over gRPC;
   DESIGN §23.4). `codex` passes it as `--output-schema` and returns the
   final answer as `RunResult.Outputs`, which the runner takes over
   `.bloomery/outputs.json`; `ignoreOutputsSchema` turns that off for a
   model that refuses structured output. `opencode` adds the schema to its
   instructions, and the agent writes the file as before.
4. **Gateway models** are described in the harness configuration,
   `models: {<name>: {contextWindow, maxOutputTokens, pricing: {input,
   cachedInput, output}}}` (USD per million tokens), plus
   `reasoningEffort` for Codex. Codex gets the context window and a
   compaction limit at 90% of it; the harness computes the cost from the
   prices. OpenCode gets `limit` and `cost` and reports the cost itself.
   Codex still prints its "model metadata not found" warning: the harness
   does not fabricate a catalog entry.
5. **The `cli` profiles stay** the generic path, for any CLI and for
   trying a new CLI version without a release. Use `codex` or `opencode`
   when nodes set `allowedTools` or `outputsSchema`, or when the cost must
   be reported without a metering gateway; a profile refuses the first and
   ignores the second.

## Consequences

- Nodes with `allowedTools` can run on Codex and OpenCode, and the policy
  holds even though neither CLI has an allowlist flag: denied calls are
  reported to the model and appear in the task log.
- Codex's allowlist rests on its hook contract (tool names, exit code 2);
  a Codex release that renames tools makes the hook block them, which
  fails safe, and bumping the CLI version means re-running the
  `realagent` tests. If the hook cannot run at all (no `sh`), Codex's
  behaviour for a failed hook decides; the harness runs Codex itself
  through `sh`, so a sandbox without it cannot run the harness.
- For a model Codex has no metadata for, the model writes edits as an
  `apply_patch` heredoc in the shell; Codex takes it out of the shell, and
  the hook sees `Bash`, then `apply_patch`. Without `Bash` the agent can
  neither read nor edit files (the run log says so); with `Bash` but
  without `Edit`, the real run showed `apply_patch` blocked and shell
  commands allowed. Allowing `Bash` without edits is therefore weak: the
  shell can write files anyway.
- Codex accepts no command patterns; a policy that needs them uses
  `opencode` or `claude-code`.
- OpenCode's MCP rule names (`<server>_<tool>`) follow how it names MCP
  tools; if that changes, MCP tools are denied, not opened.
- The two plugins are about 600 lines of code and 350 of tests each;
  shared code (skills, MCP formats, tool names, JSONL) moved into
  `harnesskit`, which `cli` and `claude-code` use too.

## Update (2026-12-22): the runner shows and enforces the schema

The runner checks the outputs of every agent and script task against
`outputsSchema` and fails the task with `outputs_invalid`; until now
nothing did, whatever the harness. An agent must know the schema it is
held to, so the runner adds it to the system prompt for every harness and
`opencode` no longer adds its own copy. Decision 3 is otherwise unchanged.
A mismatch does not get a fix round: those belong to `verify` (ADR 0013).
