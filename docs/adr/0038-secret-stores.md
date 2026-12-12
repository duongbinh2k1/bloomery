# 0038 — Secret stores

- Status: Accepted
- Date: 2026-12-12

## Context

Every credential Bloomery uses comes from an environment variable named
in configuration: `tokenEnv` and `webhookSecretEnv` of SCM providers,
`botTokenEnv` of Slack, `secretEnv` of webhook sinks, the S3 keys, the
LiteLLM master key, the OIDC client secret, a runner's provider key and
MCP header values. Plugins read the variable once, when they are built.

Organizations keep these in Vault or a cloud secret manager, rotate them,
and do not want them in a process environment or a deployment manifest.
Rotating one today means restarting the server.

## Decision

### Names stay; where a name comes from is configured

Configuration keeps naming secrets by variable name (`tokenEnv:
GITHUB_TOKEN`). A process may map names to secret stores in a new
`secrets:` block, in server.yaml and runner.yaml alike:

```yaml
secrets:
  refresh: 5m                     # how long a value is used before it is read again
  stores:
    vault:
      plugin: vault
      config: {address: https://vault.internal:8200, auth: {kubernetes: {role: bloomery}}}
  values:
    GITHUB_TOKEN: {store: vault, path: kv/data/bloomery/github, key: token}
    SLACK_BOT_TOKEN: {store: vault, path: kv/data/bloomery/slack, key: botToken}
```

A name without an entry is read from the environment, so existing
configurations keep working and stores can be adopted one secret at a
time. A resource never holds a secret value; at most it holds a name,
resolved on the process that uses it (a runner for McpServer headers).

### Plugins ask the host, every time they use a secret

`pkg/plugin` gains the host side of a plugin's construction:

```go
type Secrets interface {
    Secret(ctx context.Context, name string) (string, error) // ErrSecretNotSet
}
type Host struct{ Secrets Secrets } // zero value: the process environment
type Factory[T any] func(ctx context.Context, cfg Config, host Host) (T, error)
```

`Factory` takes a context because building a plugin may now read a store.
Plugins check their secrets when built (a missing one still fails at
start-up) and read them again where they use them, so a rotated value is
picked up without a restart. Reading is a map lookup while the value is
fresh. Plugins never cache a secret themselves.

Out-of-process plugins receive the names in their `env:` list resolved
through the same `Secrets` when they are started; they see a rotation
when they are restarted.

### Stores are plugins

`pkg/plugin/secrets` defines a `Store`:

```go
type Secret struct {
    Value     string
    Version   string    // changes when the value changes, if the store knows
    ExpiresAt time.Time // a lease end; zero when the value does not expire
}
type Store interface {
    Info() Info
    Get(ctx context.Context, path, key string) (Secret, error) // ErrNotFound, ErrForbidden
}
```

`key` picks one field of a secret that holds several; `""` asks for the
secret's whole value (a file's content; for Vault, whose secrets are sets
of fields, only a set of one has one). Builtins:

- `vault`: any read path (KV v2 `<mount>/data/<path>`, KV v1, dynamic
  engines), with `X-Vault-Namespace`. It logs in with a token (from an
  environment variable or a file), Kubernetes auth (the pod's service
  account token) or AppRole, and logs in again before its token expires.
  A dynamic secret's `lease_duration` becomes `ExpiresAt`.
- `file`: one file per secret under a directory, for Kubernetes secret
  volumes, the Secrets Store CSI driver or Vault Agent templates. A file
  holding a JSON object can be read by key.

AWS Secrets Manager and GCP Secret Manager stores follow in their own
change; until then the CSI driver serves them through `file`.

Stores are built from the process environment only: a store's own
credentials cannot come from another store.

### The resolver caches, refreshes and degrades predictably

`internal/secrets` implements `Secrets` for server and runner:

- every mapped value is read at start-up; a failure stops the process;
- a value is reused until `refresh` passes or one minute before its
  lease ends, whichever is first; concurrent callers share one read;
- when a read fails, the previous value is kept until its lease ends (or
  for `maxStale`, default one hour, if it has none), with a warning;
  then `Secret` fails, and the plugin call that needed it fails;
- values are never logged; names, stores and paths are, at debug.

## Consequences

- Credentials can live in Vault or behind a CSI driver, and rotate
  without a restart.
- The `Factory` signature changes for every plugin (`pkg/` interface:
  DESIGN §23 and conformance change with it). External plugins rebuild
  against the new `grpcadapter.Serve` signature; the wire protocol is
  unchanged and they still get values as environment variables.
- Dynamic secrets are read again rather than renewed; their leases are
  not revoked. Operators keep their TTL above `refresh`.
- The database URL, the runner join token and the users file stay where
  they are: they are needed before any store can be reached.

## Alternatives considered

- **Placeholders expanded in server.yaml (`${vault:…}`).** Values would be
  read once at start-up: no rotation, and the expanded values would sit
  in the parsed configuration.
- **Writing fetched values into the process environment.** Child
  processes (the process sandbox, harness CLIs) would inherit them.
- **Secret references in resources (`secretRef:` in a McpServer).** A
  resource is readable by everyone who can read its scope; a reference
  would let anyone who can apply a resource ask a runner for any secret
  its store can read. Names resolved by the process that owns the
  mapping keep that decision with the operator.
- **A secrets sidecar (Vault Agent only).** Works today through `file`,
  but Bloomery would still need restarts to see a rotation.
