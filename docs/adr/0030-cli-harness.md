# 0030 — Declarative `cli` harness

- Status: Accepted
- Date: 2026-12-12

## Context

v0.1 ships two harnesses: `mock` and `claude-code` (ADR 0014). Teams
already use other coding agents, and every major one has a headless mode:
`codex exec`, `gemini -p`, `opencode run`, `goose run`, `aider --message`,
`copilot -p`, `cursor agent -p`. A plugin per agent means a release of
Bloomery every time one of them renames a flag, and the long tail would
never be covered.

What a harness does for these CLIs is the same each time:

- build a command line;
- put the prompt on stdin or in an argument;
- point the CLI at the gateway with an environment variable;
- write skills and MCP configuration where the CLI reads them;
- read a session id, token counts and sometimes cost from its output.

Only names and paths differ.

Two constraints from the existing design apply:

- Policy fields that restrict the agent (`agent.allowedTools`, skills, MCP
  servers) must not be dropped silently. A harness that cannot pass a
  restriction to its CLI must refuse the task, as the runner already does
  for a harness it does not have.
- The harness writes only under `.bloomery/harness/`, which the runner
  never commits, and the gateway key never reaches a file.

## Decision

Add a builtin harness `cli` (`plugins/harness-cli`, importing only `pkg/`)
whose behaviour is a **profile** in the runner's `harnessConfig`:

```yaml
harnesses: [codex]
harnessPlugins: {codex: cli}       # name in workflows -> plugin; default: same name
harnessConfig:
  codex:
    command: [codex]
    args:                            # groups; a group using an empty variable is left out
      - [exec, --json, --skip-git-repo-check, --sandbox, workspace-write]
      - [--model, "${model}"]
    resumeArgs:                      # replaces args on Resume; none = no resume
      - [exec, resume, --json, --skip-git-repo-check, "${session}"]
    prompt: stdin                    # stdin (default) | arg (appended last)
    env:
      CODEX_HOME: "${stateDir}/codex"
      OPENAI_BASE_URL: "${gatewayURL}"
      CODEX_API_KEY: "${gatewayKey}"
    skillsDir: codex/skills          # under .bloomery/harness/
    mcp: {file: codex/config.toml, format: codex}
    output:
      format: jsonl                  # json | jsonl | text
      sessionID: [thread_id]
      inputTokens: [usage.input_tokens]
      outputTokens: [usage.output_tokens]
```

Rules:

- **Variables:**
  - `${model}`, `${maxTurns}`, `${allowedTools}` (joined by
    `toolsSeparator`, default `,`), `${systemPrompt}`, `${prompt}`,
    `${session}`, `${gatewayURL}`, `${gatewayKey}`, `${stateDir}`,
    `${mcpConfig}` and `${skillsDir}`.
  - An unknown variable is a configuration error when the runner starts.
  - In `args` and `resumeArgs`, a group that uses a variable whose value
    is empty is left out, so `[--model, "${model}"]` disappears when the
    JobSpec names no model.
  - In `env`, an entry whose value is empty after substitution is left
    out.
  - `${gatewayKey}` is allowed only in `env`, so it never appears in a
    process listing or a file.
  - `${stateDir}` may only begin a value. In `env` it becomes an absolute
    path, resolved by the shell inside the sandbox as `claude-code` does,
    so the harness never needs host or container paths.
- **System prompt:** if no group uses `${systemPrompt}`, the system prompt
  is put before the prompt, separated by a blank line. Most CLIs have no
  separate flag for it.
- **Refuse, don't drop:** `Prepare` fails with `harness_failed` when the
  JobSpec sets something the profile cannot pass. This covers:
  - `allowedTools` without `${allowedTools}`;
  - skills without `skillsDir`;
  - MCP servers without `mcp`.

  `maxTurns` without `${maxTurns}` is reported on the task log and
  ignored, because the gateway budget is the hard stop for cost.
- **MCP formats:** `mcpServers` (the JSON shape used by Claude Code,
  Cursor and others) and `codex` (TOML `[mcp_servers.<name>]`). More
  formats are added as data, not as new harnesses.
- **Paths:** `skillsDir` and `mcp.file` are relative and must stay under
  `.bloomery/harness/`. The profile cannot write elsewhere in the
  workspace.
- **Output:**
  - Paths are dotted keys. Each field lists paths tried in order, and for
    token counts every listed path is added.
  - With `jsonl`, the session id is the first value found, and tokens and
    cost are summed over all events.
  - With `json`, the last JSON object printed is read.
  - With `text`, nothing is read: no session, so no resume, and no usage.
  - `failure` lists paths whose true or non-empty value makes a run with
    exit code 0 count as failed.
  - Cost the CLI does not report stays 0. The gateway's figure is
    authoritative anyway (§16.1).
- **Info:** evidence already records the harness name from the JobSpec
  (`codex`), so `Info().Name` stays `cli`.
  - `SupportsResume` is true when `resumeArgs` is set and the output yields
    a session id.
  - `SupportsMCP` and `SupportsSkills` follow the profile.
  - `Version` is the profile's `version`, so evidence records which
    profile ran.
- **Runner:** a new `harnessPlugins` map lets several names share one
  plugin. Without an entry, the plugin is the name itself, as before.

Ready-made profiles are shipped as documentation (`examples/harnesses/`),
each marked with the CLI version it was checked against. They are not
compiled in, so a renamed flag is fixed in YAML without a release.
`claude-code` stays a dedicated harness, because its output and resume are
already handled in full.

## Consequences

- Any agent with a headless mode can run in Bloomery without code, under
  the same sandbox, gateway, budget and evidence rules.
- Profiles drift as CLIs change. They are checked by a fake-CLI test in
  the repository and by the `realagent` tests where the CLI is installed.
- Workflows that set `allowedTools` in Claude Code's syntax fail on other
  harnesses instead of running unrestricted. Their tool names differ, so
  `allowedTools` belongs on nodes that pin a harness.
- First-class Codex and OpenCode harnesses (BACKLOG) can replace a profile
  under the same name when they need more than a profile can express,
  such as structured output schemas.
