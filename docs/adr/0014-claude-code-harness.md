# 0014 — Claude Code harness: invocation and state

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §15.2 says the `claude-code` harness writes skills and MCP config
"into the project's" directories in the workspace. Everything in the
workspace is committed by the runner, the repository may already have its own
`.claude/` and `.mcp.json`, and one harness instance serves many sandboxes,
so per-task settings (including the gateway key) cannot live on the harness.

## Decision
- `pkg/plugin/harness.StateDir = ".bloomery/harness"`: a workspace directory
  harnesses own. The runner excludes it from commits.
- The CLI runs as `claude -p --output-format json --permission-mode <mode>
  --strict-mcp-config [--resume id] [--model] [--max-turns] [--allowedTools a,b]
  [--append-system-prompt] [--mcp-config .bloomery/harness/mcp.json]`, through
  `sh -c` so that `CLAUDE_CONFIG_DIR="$PWD/.bloomery/harness/claude"` is
  absolute without the harness knowing host or container paths. The prompt
  goes on stdin (not visible in process lists, no length limit).
- Default permission mode `dontAsk`: tools outside `allowedTools` are denied
  without prompting. `--strict-mcp-config` ignores the repository's MCP files.
- Skills are unpacked to `$CLAUDE_CONFIG_DIR/skills/<name>/`; session
  transcripts also land under `CLAUDE_CONFIG_DIR`, which is what makes
  `--resume` work across the verify loop's rounds in the same sandbox.
- What `Prepare` receives is kept in memory per sandbox id (pruned after
  48 h). The gateway key reaches the CLI as `ANTHROPIC_API_KEY` and is never
  written into the workspace. `DISABLE_AUTOUPDATER` and
  `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` are set so the CLI only talks to
  the gateway.
- A result with `is_error` or a subtype other than `success` (for example
  `error_max_turns`) is a failed run (exit 1), not a harness error. A CLI that
  exits non-zero without a result is a failed run with its exit code.
- Tests use `testdata/fake-claude` (same flags, same JSON); the real CLI is
  tested behind the `realagent` tag. Conformance runs both builtins.

## Consequences
- The runner adds a system prompt about `.bloomery/outputs.json` and the state
  directory (DESIGN §15.3).
- Skills and MCP server definitions are not yet delivered by the runner: the
  JobSpec only names them (`docs/BACKLOG.md`).

## Alternatives considered
- Writing into the repository's `.claude/` and `.mcp.json`: committed with the
  agent's work, and clashes with files the project already has.
- `$HOME` inside the sandbox: the process sandbox has no path namespace, so
  the harness cannot address it portably through `PutFiles`.
