# Plugins

Everything that touches an outside system is a plugin: sandboxes, agent
harnesses, SCMs, the model gateway, signing, artifact storage, actions,
event sinks and test data. The core keeps the semantics. Reference:
DESIGN §23, ADR 0023 (out-of-process protocol), ADR 0024 (OCI packaging).

## Builtin plugins

| interface | builtins |
|---|---|
| sandbox | `process` (dev/test, low assurance), `docker` (Docker or Podman, egress proxy) |
| harness | `mock` (scripted, for tests and demos), `claude-code`, `cli` (any agent CLI from a profile) |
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
      - [exec, --json, --skip-git-repo-check, --sandbox, workspace-write]
      - [--model, "${model}"]      # left out when the node names no model
    env:
      CODEX_HOME: "${stateDir}/codex"
      CODEX_API_KEY: "${gatewayKey}"
    output: {format: jsonl, sessionID: [thread_id]}
```

Then use the name in a workflow (`agent: {harness: codex}`) and allow it
in policy (`agent.allowedHarnesses`).

- **What you write:** the command and argument groups, the environment,
  where skills and MCP configuration go (`skillsDir`,
  `mcp: {file, format}`), and how to read the output (`json`, `jsonl` or
  `text`, with dotted paths to the session id, tokens, cost and failure
  markers). DESIGN §15.2 lists every key and variable.
- **What stays enforced:** the agent runs in the same sandbox, its model
  calls go through the gateway with the task's capped key (`${gatewayKey}`
  is only allowed in `env`), and evidence records the harness name and the
  profile's `version`.
- **Refused, not dropped:** a node that sets `allowedTools`, skills or MCP
  servers fails with `harness_failed` on a profile that cannot pass them.
  Tool names differ between agents, so set `allowedTools` only on nodes
  that pin a harness that understands them.
- **Check the profile:** the example profiles were written from each
  CLI's documentation. Run one node with the real CLI first, and set
  `version` when you change a profile.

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
