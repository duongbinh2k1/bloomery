# 0055 — AGENTS.md for Claude Code

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0008 keeps project guidance in the repository's `AGENTS.md` and left
one gap open: agents that look for another file. Claude Code was the
example, since it read `CLAUDE.md`.

Claude Code now reads `AGENTS.md` itself. Its memory documentation
(<https://code.claude.com/docs/en/memory#agents-md>, read 2026-12-12)
says:

- From v2.1.277 it reads `AGENTS.md` and `.claude/AGENTS.md` in the
  working directory and above it, plus a subdirectory's `AGENTS.md` when
  it opens a file there. It does this only when there is no `CLAUDE.md`,
  `.claude/CLAUDE.md` or `CLAUDE.local.md` in the working directory or
  above it. A user-level `CLAUDE.md` does not count.
- Before v2.1.281, sessions with telemetry turned off read `CLAUDE.md`
  files only. The harness always turns it off
  (`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, ADR 0014), so v2.1.281
  is the first version that reads `AGENTS.md` in a Bloomery run.
- When a session cannot read `AGENTS.md` itself, the page says to import
  it from a `CLAUDE.md` with `@AGENTS.md`. Imports resolve against the
  file that holds them.

The fix is therefore needed only for older CLIs, and those still run: the
CLI installed on the machine where this was written is v2.1.116.
Operators choose the version in their sandbox images.

Mechanisms weighed for an older CLI:

- **`--append-system-prompt` with the file's text.** The harness already
  passes the system prompt this way. The text would become a
  command-line argument, and Linux caps one argument at 128 KiB, so a
  large `AGENTS.md` would need a cap. Passing the flag together with
  `--append-system-prompt-file` needs v2.1.283
  (<https://code.claude.com/docs/en/cli-reference#system-prompt-flags>),
  so the file form does not help on exactly the versions that need it.
- **A `CLAUDE.md` with `@AGENTS.md` in the repository.** This is what the
  documentation recommends, but the agent's commit would include it.
- **The same import in the user-level `CLAUDE.md` of the harness's own
  `CLAUDE_CONFIG_DIR`** (`.bloomery/harness/claude/`, never committed).
  This uses Claude Code's documented import, needs no size cap, and
  leaves the repository untouched.

Run against v2.1.116 with a local server that records the API request,
the third mechanism delivered the `AGENTS.md` text in the system prompt.
The same check went through the harness's `Prepare` and `Run`.

On a CLI that reads `AGENTS.md` itself, the import would load it a
second time. The documentation warns against duplicates such as a
`SessionStart` hook that prints the file. So the harness must know the
version.

## Decision

The `claude-code` harness's `Prepare` probes the workspace with one
`sh` command in the sandbox. If there is an `AGENTS.md` file and none of
`CLAUDE.md`, `.claude/CLAUDE.md` or `CLAUDE.local.md`, the probe runs the
configured command with `--version`. Otherwise the probe does not start
the CLI at all.

- **Version before 2.1.281:** the harness writes `@../../../AGENTS.md`
  to `CLAUDE_CONFIG_DIR/CLAUDE.md`, which is Claude Code's user-level
  memory. The run log says so on every invocation.
- **2.1.281 or later:** the harness writes nothing and Claude Code
  reads the file itself.
- **Version unreadable** (a wrapper command, or a CLI that fails): the
  harness writes nothing and the run log says it left `AGENTS.md` to the
  CLI. Loading it twice is not worth guessing.
- `Prepare` writes `CLAUDE_CONFIG_DIR/CLAUDE.md` every time, empty when
  nothing is imported. A second `Prepare` in the same workspace then
  replaces an earlier import, and the file keeps the config directory
  present (the old `.keep` file is gone).

Only the root of the working tree is checked: directories above it lie
outside the repository. Claude Code expands the import each session, so
it follows edits the agent makes to `AGENTS.md`.

The `harness.Harness` interface does not change, so DESIGN §23 and the
conformance suites stay as they are.

Other harnesses:

- **`mock`** reads no instructions.
- **`cli` profiles (ADR 0030)** follow their CLI.
  - Codex reads `AGENTS.md` itself
    (<https://developers.openai.com/codex/guides/agents-md>, now served
    at <https://learn.chatgpt.com/docs/agent-configuration/agents-md>).
    The page does not say whether `codex exec` does too, so check that
    with the profile.
  - Gemini CLI reads `GEMINI.md` unless `context.fileName` in its
    `settings.json` names `AGENTS.md`
    (<https://geminicli.com/docs/cli/gemini-md/>). A profile can only
    write under `.bloomery/harness/`, so set this in the sandbox image's
    user settings.
  - Aider reads no instruction file by itself. `--read AGENTS.md` adds
    it read-only
    (<https://aider.chat/docs/usage/conventions.html>). The page does not
    say what happens when the file is missing, so the example profile
    does not add it.

  The example profiles in `examples/harnesses/` say this. Bloomery
  writes no harness-specific copies of `AGENTS.md`.

## Consequences

- With the `claude-code` harness, a repository's `AGENTS.md` reaches the
  agent on every Claude Code version when the repository has no
  `CLAUDE.md`. A repository with a `CLAUDE.md` gets what Claude Code
  gives it, as on a developer's machine.
- On an older CLI the agent sees only the root `AGENTS.md`, framed as
  user-level instructions. Nested `AGENTS.md` files and
  `.claude/AGENTS.md` need v2.1.281 or later.
- `Prepare` starts the CLI once more (`--version`) when the repository
  has an `AGENTS.md` and no `CLAUDE.md`.
- The version threshold comes from documentation. If a later Claude Code
  changes when it reads `AGENTS.md`, `nativeAgentsMD` in
  `plugins/harness-claudecode/agentsmd.go` changes with it. The
  `realagent` test `TestRealCLIReadsAgentsMD` checks the result with the
  installed CLI.
- When the image is upgraded past 2.1.281, the import stops without any
  configuration change.

## Alternatives considered

- **Do nothing and require v2.1.281.** This needs the least code, but
  older images would silently drop the guidance. Refusing them would
  break runs that work today.
- **Always import, and turn off Claude Code's own reading** through
  `--settings` (`pluginConfigs` → `instructionFiles: claude-md`). Every
  version would behave the same. But it overrides the operator's
  settings, needs two plugin ids across versions, and loses nested
  `AGENTS.md` support on new CLIs.
- **`--add-dir` with `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD`.**
  A `CLAUDE.md` loaded this way does not stop Claude Code from reading
  `AGENTS.md` itself, so a new CLI would load it twice. It also widens
  the directories the agent may use.
