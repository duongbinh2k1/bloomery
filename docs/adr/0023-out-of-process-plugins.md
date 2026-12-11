# 0023. Out-of-process plugins

- Status: accepted
- Date: 2026-12-11
- Milestone: M9

## Context

DESIGN §23.2 promises plugins that run as child processes over gRPC with
go-plugin, for sandbox, harness, scm, signer and gateway. It leaves open
how a plugin is configured and named, how errors that callers test with
`errors.Is` cross the process boundary, how a harness reaches the sandbox
it runs in (the sandbox lives in the host), and what the child process
inherits from the host.

## Decision

- **Protocol.** `proto/bloomery/plugin/v1alpha1` has one service per
  interface, one RPC per method, plain gRPC (not Connect) because go-plugin
  carries gRPC. Every service starts with `Init(config_json)`, which builds
  the implementation from the `config:` block through the plugin's
  factory. Values the Go interface returns without a context (`Info`, the
  signer's key) are read once at `Init` and cached by the client. Command
  and agent output streams back in ≤ 32 KiB chunks; stdin streams in.
  Request/response naming lint rules are relaxed for this package only.
- **Errors.** The interfaces' sentinel errors (`os.ErrNotExist`,
  `sandbox.ErrNotSupported`, `harness.ErrResumeNotSupported`,
  `scm.ErrBranchNotFound`, `scm.ErrNotFound`, `scm.ErrNotSupported`,
  `scm.ErrIgnoredEvent`, `gateway.ErrUnknownKey`) travel as a gRPC code plus
  a reason prefix in the status message; the client wraps the same
  sentinel again, so callers keep using `errors.Is`. Other errors arrive
  with their text.
- **Harness callback.** For each harness call the host serves the sandbox
  to the plugin on a go-plugin broker connection (one per harness client),
  for the duration of the call. The plugin may run commands and move
  files; it cannot destroy the sandbox.
- **Process.** `grpcadapter.Launch` starts the binary with go-plugin's
  handshake (`BLOOMERY_PLUGIN=v1alpha1`) and automatic mTLS, gRPC only. The
  child gets `PATH`, `HOME`, `TMPDIR`, `LANG`, `TZ` and the variables the
  operator names in `env:`, nothing else: the server's database URL and
  secrets do not leak to third-party code. A crash fails the calls in
  flight and leaves the host running.
- **Naming.** `server.yaml` and `runner.yaml` get a `plugins:` map from a
  name to `{path, env}`; that name is then accepted wherever a builtin
  name is (`sandbox.plugin`, `harnesses`, `scm` keys, `signer.plugin`,
  `gateway.plugin`). A name that is also a builtin is rejected.
  `pkg/pluginhost` resolves names and stops the processes; it lives in
  `pkg/` because the runner may not import `internal/`.
- **Scope.** The optional interfaces `sandbox.TemplateBuilder` and
  `sandbox.Attacher` are not carried yet; an external provider gets setup
  run inside every sandbox and no helper services (BACKLOG). Artifact
  stores, event sinks, actions and data providers stay builtin-only in
  v0.1.
- **Conformance.** Every builtin of the five interfaces also runs its
  conformance suite through the adapter in one process
  (`grpcadapter.Connect`), and `examples/plugins/sandbox-echo` runs the
  sandbox suite as a real child process.

## Consequences

- Third parties can ship a sandbox, harness, SCM, signer or gateway without
  rebuilding Bloomery, using only `pkg/`.
- Plugins that need a secret must have it named in `env:`; forgetting it
  fails at the plugin's `Init`, which surfaces at startup.
- Distribution (OCI + cosign) builds on `plugins:` paths; see ADR 0024.
