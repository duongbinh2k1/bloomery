# Plugins

Everything that touches an outside system is a plugin: sandboxes, agent
harnesses, SCMs, the model gateway, signing, artifact storage, actions,
event sinks and test data. The core keeps the semantics. Reference:
DESIGN §23, ADR 0023 (out-of-process protocol), ADR 0024 (OCI packaging).

## Builtin plugins

| interface | builtins |
|---|---|
| sandbox | `process` (dev/test, low assurance), `docker` (Docker or Podman, egress proxy) |
| harness | `mock` (scripted, for tests and demos), `claude-code`, `codex`, `opencode`, `cli` (any agent CLI from a profile) |
| scm | `local` (bare repositories on disk), `gitlab`, `github` (token or GitHub App), `bitbucket` (Bitbucket Cloud) |
| gateway | `passthrough`, `litellm` (one capped virtual key per task) |
| signer | `file` (Ed25519 key on disk) |
| artifact | `fs`, `s3` (any S3-compatible store) |
| action | `scm.openMergeRequest`, `scm.comment` |
| events | `webhook` (CloudEvents, HMAC-signed) |
| chat | `slack`, `teams` (approvals in a channel) |
| tracker | `jira` |
| secrets | `vault`, `file`, `aws-secretsmanager`, `gcp-secretmanager` |
| data | `none`, `seed` |

Pick them in `server.yaml` (`scm`, `gateway`, `signer`, `artifactStore`,
`eventSinks`, `chat`, `trackers`, `secrets`) and `runner.yaml` (`sandbox`, `harnesses`). See DESIGN §27
for every key.

## Codex and OpenCode

The `codex` and `opencode` harnesses run the OpenAI Codex CLI and
OpenCode with what a profile cannot do (ADR 0074): they enforce the
node's `allowedTools` and report a cost, and `codex` holds the final
answer to the node's `outputsSchema`. Both were checked against the
versions in `examples/real-run/Containerfile.cli` (Codex 0.177.4,
OpenCode 1.19.6) behind LiteLLM.

```yaml
harnesses: [claude-code, codex, opencode]
harnessConfig:
  codex:
    models:                       # gateway models the CLI does not know
      deepseek-flash-openai:
        contextWindow: 128000     # Codex compacts at 90% of it
        reasoningEffort: low      # optional, Codex only
        pricing: {input: 0.30, cachedInput: 0.006, output: 1.20}   # USD per 1M tokens
    # ignoreOutputsSchema: true   # for a model that refuses structured output
  opencode:
    models:
      deepseek-flash-openai:
        contextWindow: 128000
        maxOutputTokens: 8192
        pricing: {input: 0.30, cachedInput: 0.006, output: 1.20}
```

Both also take `command` (default `codex` / `opencode`) and `env` (no
secrets). The gateway key reaches the CLI only in the environment;
configuration, sessions and skills live in the harness state directory,
which is never committed. Both read the repository's `AGENTS.md`
themselves.

What each one does with the node's settings:

| Setting | `codex` | `opencode` |
|---|---|---|
| `allowedTools` | a PreToolUse hook blocks every other tool; MCP tools also restricted per server (`enabled_tools`) | `permission` rules: everything denied, then each allowed tool |
| `Bash(cmd *)` patterns | refused: Codex has no command allowlist | enforced per command, also inside `a && b` |
| `outputsSchema` | `--output-schema`; the final answer becomes the outputs | no flag; the agent writes `.bloomery/outputs.json` |
| `maxTurns` | not enforced (logged); the budget applies | the agent's step limit |
| system prompt | `developer_instructions` | `instructions` file |
| cost | computed from `models.<name>.pricing` | priced by OpenCode from the same prices |
| skills / MCP / resume | yes / yes / yes | yes / yes / yes |
| gateway refuses a spent key | the node waits for a raise (`turn.failed`) | the node waits for a raise (`error` event) |

Policies name tools as Claude Code does. On `codex`, `Edit`, `Write` and
`MultiEdit` allow `apply_patch`, `Bash` allows the shell, `WebSearch`
web search (off otherwise), `TodoWrite` the plan tool, `mcp__jira` or
`mcp__jira__search` MCP tools; `Read`, `Glob`, `Grep`, `LS`, `WebFetch`
and `Skill` add nothing, since Codex reads and searches through its shell
(without `Bash` it cannot read files). On `opencode`, the names map to
its permissions (`Read` → `read`, `Edit`/`Write` → `edit`, `Bash(go test
*)` → a bash pattern, and so on). A name a harness cannot enforce, or
does not know, fails the task with `harness_failed` before the agent
starts, never runs unrestricted.

Use `codex` or `opencode` when nodes set `allowedTools` or
`outputsSchema`, or when no metering gateway reports the cost. Keep the
`cli` profiles for other CLIs, or to try a new CLI version before the
harness is checked against it. Codex still warns that it has no metadata
for a gateway model; the context window you give it is what matters.

## Using another agent CLI

The `cli` harness runs any agent that has a headless mode (Codex, Gemini
CLI, Aider, goose, OpenCode...) from a profile in `runner.yaml`, without
a plugin per agent (ADR 0030). Start from a file in `examples/harnesses/`
and merge it into `runner.yaml`:

```yaml
harnesses: [claude-code, codex]
harnessPlugins: {codex: cli}       # the name workflows use -> the plugin
harnessConfig:
  codex:
    command: [codex]
    args:
      - [exec, --json, --skip-git-repo-check, --dangerously-bypass-approvals-and-sandbox]
      - [--model, "${model}"]      # left out when the node names no model
      - [-c, 'openai_base_url="${gatewayURL}/v1"']
    env:
      CODEX_HOME: "${stateDir}/codex"
      CODEX_API_KEY: "${gatewayKey}"
    files: {codex/.keep: ""}       # Codex wants CODEX_HOME to exist
    output: {format: jsonl, sessionID: [thread_id], failure: [type=turn.failed]}
```

Then use the name in a workflow (`agent: {harness: codex}`) and allow it
in policy (`agent.allowedHarnesses`).

- **What you write:** the command and argument groups, the environment,
  where skills and MCP configuration go (`skillsDir`,
  `mcp: {file, format}`), fixed settings files the CLI reads (`files`,
  under the state directory, no variables), and how to read the output
  (`json`, `jsonl` or `text`, with dotted paths to the session id, tokens,
  cost and failure markers). DESIGN §15.2 lists every key and variable.
- **What stays enforced:** the agent runs in the same sandbox, its model
  calls go through the gateway with the task's capped key (`${gatewayKey}`
  is only allowed in `env`), and evidence records the harness name and the
  profile's `version`.
- **Refused, not dropped:** a node that sets `allowedTools`, skills or MCP
  servers fails with `harness_failed` on a profile that cannot pass them.
  Tool names differ between agents, so set `allowedTools` only on nodes
  that pin a harness that understands them.
- **Check the profile:** set `version` when you change a profile, and run
  one node with the real CLI after upgrading it. The `realagent` tests in
  `plugins/harness-cli` run each shipped profile against the installed
  CLI.

### The shipped profiles

`examples/harnesses/` has profiles for Codex, Gemini CLI, OpenCode,
Aider, goose and GitHub Copilot CLI, run for real (the first four on
2026-12-13, goose and Copilot CLI on 2026-12-15) with the versions below
(`examples/real-run/Containerfile.cli` installs exactly these), DeepSeek
behind LiteLLM, in podman sandboxes whose egress reached only the
gateway. `examples/real-run/README.md` shows how to run them (ADR 0072).

| Profile | Version | Gateway API it needs | Resume | Skills / MCP | Usage read | Budget refusal seen |
|---|---|---|---|---|---|---|
| `codex` | 0.177.4 | OpenAI Responses (`/v1/responses`) | yes | yes / yes | tokens | yes (failure event) |
| `gemini` | 0.73.0 | Gemini (`/v1beta/models/...`) | yes | yes / no | tokens | yes (stderr) |
| `opencode` | 1.19.6 | OpenAI chat completions (`/v1`) | yes | yes / yes | tokens, cost when OpenCode knows the model | yes (failure event) |
| `aider` | 0.86.2 | OpenAI chat completions (`/v1`) | no | no / no | none (text output) | no |
| `goose` | 1.63.0 | OpenAI chat completions (`/v1`) | no | yes / no | tokens | yes (failure event) |
| `copilot` | 1.0.127 | OpenAI chat completions (`/v1`) | yes | yes / yes | output tokens | yes (failure event) |

When the gateway refuses a spent key, the `cli` harness looks for the
refusal in the events the profile's `output.failure` marks as failures
and in the last 16 KiB of the CLI's stderr; a run that failed with it
blocks the node until its owner raises the budget, as with the native
harnesses (ADR 0073). "Budget refusal seen" was checked with a LiteLLM key
capped at $0, which the gateway refuses before calling any model.

The gateway is the real requirement. Each CLI speaks one API, and the
model behind the gateway has to work through it:

- **Codex** uses only the Responses API and sends freeform tools. Behind
  LiteLLM, route the model as `openai/` (LiteLLM translates Responses to
  chat completions); through LiteLLM's Anthropic route DeepSeek rejects
  the tools. Codex's own sandbox cannot start in an unprivileged
  container and `codex exec` rejects every approval, so the profile turns
  both off; Bloomery's sandbox is the boundary.
- **Gemini CLI** needs a Gemini-format endpoint: Google AI Studio, or
  LiteLLM, which serves it for any model. With `GOOGLE_GEMINI_BASE_URL`
  set, headless mode refuses to start ("Invalid auth method selected"),
  so the profile's settings file selects the API-key auth. Behind LiteLLM
  with DeepSeek, the run fails after the first tool call: DeepSeek's
  thinking mode wants its reasoning back, and LiteLLM's Gemini endpoint
  neither returns it nor applies the setting that turns thinking off.
  Use it with a model that has no such requirement.
- **OpenCode** gets the gateway as a custom provider in
  `OPENCODE_CONFIG_CONTENT`. It tries `registry.npmjs.org` at start; the
  sandbox denies it and the run goes on.
- **Aider** exits 0 even when every model call failed, the gateway's
  budget refusal included (it prints a Python traceback without the
  gateway's message), so let the node's checks or `produces` catch a run
  that did nothing. It runs with
  `--no-git` (the sandbox's work tree has no `.git`) and without its repo
  map, whose cache would land in the commit.
- **goose** runs with `--no-session`: it prints its session id only in a
  text banner, so the profile cannot resume. Its MCP extensions use a
  configuration format of their own, which the profile does not write;
  give MCP servers to another CLI. The profile keeps goose's
  configuration under the state directory (`XDG_*`) and turns its
  keyring off, since the sandbox has none.
- **GitHub Copilot CLI** reaches the gateway as its own provider
  (`COPILOT_PROVIDER_BASE_URL`, `COPILOT_PROVIDER_API_KEY`); it needs no
  GitHub sign-in then. It reports only output tokens, so the cost comes
  from the gateway's key, as for every harness. Its tools all run
  (`--allow-all-tools`) since the sandbox is the boundary, and
  `allowedTools` cannot be passed (a node with them is refused).
- **DeepSeek** in thinking mode needs its `reasoning_content` sent back
  after a tool call, which these CLIs do not do through an OpenAI-format
  gateway; `examples/real-run/gateway/litellm.yaml` turns thinking off for
  the model they use.
- The CLIs also try to reach their vendors (update checks, telemetry,
  price lists: `chatgpt.com`, `github.com`, `raw.githubusercontent.com`).
  The egress proxy denies these and the runs succeed.

## Out-of-process plugins

Sandbox, harness, scm, signer and gateway plugins can also be separate
binaries. They run as child processes speaking gRPC over a local,
mutually-authenticated connection; a plugin crash fails its calls, not the
server or runner. The child gets a minimal environment (PATH, HOME, TMPDIR,
LANG, TZ) plus the variables you name.

### Writing one

Use only `pkg/` and serve your implementation:

```go
package main

import (
	"context"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/grpcadapter"
	"github.com/duongbinh2k1/bloomery/pkg/plugin/sandbox"
)

func main() {
	grpcadapter.Serve(func(ctx context.Context, cfg plugin.Config, host plugin.Host) (sandbox.Provider, error) {
		var c MyConfig
		if err := cfg.Decode(&c); err != nil {
			return nil, err
		}
		return newProvider(c)
	})
}
```

Read secrets with `host.Var(c.TokenEnv).Get(ctx)` where you use them.
In the plugin process the names listed under `env:` in the host's config
arrive as environment variables, already resolved from the host's
[secret stores](operations.md#secret-stores).

`examples/plugins/sandbox-echo` is a complete sandbox plugin.

### Testing it

Every interface has a conformance suite. Run it against your binary:

```bash
go build -o /tmp/my-sandbox ./cmd/my-sandbox
go test ./conformance/sandbox -run TestExternalPlugin -args -plugin=/tmp/my-sandbox
```

### Using a local binary

```yaml
# server.yaml or runner.yaml
plugins:
  my-sandbox: {path: /opt/bloomery/plugins/my-sandbox, env: [MY_SANDBOX_TOKEN]}
sandbox: {plugin: my-sandbox, config: {region: eu}}    # runner.yaml
```

A plugin may not take the name of a builtin.

## Distributing plugins (OCI + cosign)

Package the binaries and a manifest as one OCI artifact:

```yaml
# plugin.yaml
name: my-sandbox
interface: sandbox
version: 0.3.0
description: Firecracker sandboxes
configSchema: {type: object, properties: {region: {type: string}}}
```

```bash
bloomery plugin push oci://registry.example.com/plugins/my-sandbox:0.3.0 \
  --manifest plugin.yaml \
  --binary linux/amd64=dist/my-sandbox-linux-amd64 \
  --binary linux/arm64=dist/my-sandbox-linux-arm64
# prints the digest; sign it:
cosign sign --key cosign.key registry.example.com/plugins/my-sandbox@sha256:…
```

Install it pinned by digest. On a runner:

```yaml
# runner.yaml
plugins:
  my-sandbox:
    oci: oci://registry.example.com/plugins/my-sandbox
    digest: "sha256:…"
    publicKeys: [/etc/bloomery/cosign.pub]
```

On the server, as a resource (loaded at start when `pluginTrust.publicKeys`
is set in server.yaml):

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: PluginInstall
metadata: {name: my-scm, scope: org}
spec:
  ref: oci://registry.example.com/plugins/my-scm
  digest: "sha256:…"
  env: [MY_SCM_TOKEN]
```

Before anything runs, the host checks that the manifest has the pinned
digest, that a cosign signature over that digest verifies with a trusted
key, that `interface` matches, and that the binary's layer digest matches.
`bloomery plugin verify` runs the same checks by hand.
