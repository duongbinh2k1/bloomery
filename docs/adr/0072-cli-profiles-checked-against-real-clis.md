# 0072 — The `cli` profiles are checked against the real CLIs

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0030 (declarative `cli` harness), DESIGN §15.2

## Context

ADR 0030 shipped profiles for Codex, Gemini CLI and Aider written from
their documentation and tested against a fake CLI. Running each one for
real (Codex 0.177.4, Gemini CLI 0.73.0, Aider 0.86.2, and OpenCode 1.19.6
for a new profile) in podman sandboxes, with DeepSeek behind LiteLLM and
egress open only to the gateway, showed what the documentation did not:

- **Codex**: `CODEX_HOME` must exist or Codex exits at once; the profile
  only created it when a node had skills or MCP servers. Its own sandbox
  (bubblewrap) cannot start in an unprivileged container, and `codex exec`
  rejects every approval, so with `--sandbox workspace-write` the agent
  could not run a command. Reconnect retries print `type: error` events
  the run survives, so the profile's `failure: [type=error]` failed good
  runs. `openai_base_url` must end in `/v1` for LiteLLM.
- **Gemini CLI**: with `GOOGLE_GEMINI_BASE_URL` set, headless mode picks
  its "gateway" auth and then refuses it ("Invalid auth method
  selected", exit 41). The only way around is `security.auth.selectedType`
  in a settings file, which a profile could not write. `stream-json`
  output has the session id and top-level token totals, so the dynamic
  per-model keys of `json` output (BACKLOG) do not matter and resume works.
- **Aider**: the sandbox's work tree has no `.git` (the runner keeps it
  outside). `--yes-always` then answers yes to "create a git repo?", and
  Aider adds `.aider*` to `.gitignore`, which the runner commits. Its repo
  map writes `.aider.tags.cache.v4/` into the work tree.
- **OpenCode**: works from `OPENCODE_CONFIG_CONTENT` and XDG paths; its
  MCP configuration has a shape of its own (`"mcp"` with `local` and
  `remote` servers).
- **Gateway**: Codex speaks only the Responses API and sends freeform
  tools. Through LiteLLM's Anthropic route to DeepSeek every CLI's tools
  arrive as `type: custom`, which DeepSeek refuses; the OpenAI route works.
  DeepSeek's thinking mode needs its reasoning sent back after a tool
  call, which none of these CLIs does through an OpenAI-format gateway.

## Decision

1. **`files` in a profile.** A map from a relative path under the state
   directory to fixed content, written by `Prepare` before every run. The
   content takes no variables, so the gateway key never reaches a file
   (it stays in `env`, as ADR 0030 requires). A path may not be the MCP
   file or lie inside `skillsDir`. Gemini's profile writes its settings
   there; Codex's writes `codex/.keep` so `CODEX_HOME` exists.
2. **MCP format `opencode`**, added as data like the other two formats.
3. **The profiles match the CLIs as run**, each with the version it was
   checked against in `version`:
   - Codex runs with `--dangerously-bypass-approvals-and-sandbox` (Bloomery's
     sandbox is the boundary) and counts only `turn.failed` as a failure.
   - Gemini CLI uses `stream-json`, its settings file (API-key auth,
     `AGENTS.md` as context file, no usage statistics), `--skip-trust`,
     skills under its home, and resumes with `--resume <id>`.
   - Aider runs with `--no-git` and `--map-tokens 0`, and keeps its
     history files in the state directory.
   - OpenCode is a new profile: the gateway as a custom provider, the key
     read from the environment, state under XDG paths, resume with
     `--session`, skills and MCP under its config directory.
4. **The example gateway** (`examples/real-run/gateway/litellm.yaml`) gets
   an OpenAI-route model, `deepseek-flash-openai`, with thinking off, for
   these CLIs. `examples/real-run/Containerfile.cli` installs the four
   CLIs at the checked versions.
5. **Tests.** The default tests replay output recorded from each real CLI
   through its profile; `realagent` tests run each profile against the
   installed CLI and a gateway.

## Consequences

- A runner can use Codex, OpenCode and Aider behind a capped gateway key
  without code: each ran a Bloomery task (write a function and its test,
  pass the project's checks) to a commit on the run branch, with egress
  limited to the gateway and the cost metered by the gateway. Gemini CLI
  got as far as its first tool call (below).
- Gemini CLI behind LiteLLM with DeepSeek fails after its first tool call:
  LiteLLM's Gemini endpoint neither returns DeepSeek's reasoning nor
  applies `extra_body` to turn thinking off. The profile is right; the
  pairing is not. It needs a model without that requirement, or Google's
  endpoint.
- What a profile still cannot express, and so is left to the first-class
  harnesses in BACKLOG: a tool allowlist mapped from policy (none of the
  four CLIs has one a flag can carry), structured output schemas
  (`--output-schema`), Aider's usage and failures (text output that exits
  0 on errors), and Codex's model metadata (it warns and uses fallback
  metadata for models it does not know).
- Profiles drift as the CLIs change; bumping a version in
  `Containerfile.cli` means re-running the `realagent` tests.
