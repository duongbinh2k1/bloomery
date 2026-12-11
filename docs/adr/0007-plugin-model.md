# 0007 — Plugin model: builtin, out-of-process gRPC, container steps

- Status: Accepted
- Date: 2026-12-11

## Context
Everything that touches an outside system (sandbox, agent harness, SCM,
model gateway, signer, artifacts, events) must be replaceable without
forking the core (DESIGN §3, §23). Some integrators write Go, some only
have a container image, and plugins must not be able to crash the server
or reach its internals.

This number was reserved in DESIGN §31 when the design was written. The
decision held from the start; this record was written later, after
ADRs 0023 and 0024 recorded how it was built.

## Decision
Three ways to load a plugin, all behind the same public interfaces in
`pkg/plugin/...`, each with a conformance suite in `conformance/`:

1. **Builtin:** compiled into the binary and registered by name in a typed
   registry. Builtins use exactly the public interface.
2. **Out-of-process:** a child process speaking gRPC through go-plugin.
   A crash fails only the operation that used it. Details: ADR 0023.
3. **Container step:** a `script` node runs a command in a sandbox built
   from a `SandboxTemplate` image, and each node may name its own template
   (`sandbox:`). Nothing to implement, no SDK. DESIGN §23.2 describes this
   as running "an arbitrary image"; as built, the image always comes from
   a SandboxTemplate, so it is reviewed as a resource like any other.

External plugins are distributed as OCI artifacts signed with cosign and
pinned by digest in a `PluginInstall` (ADR 0024).

## Consequences
- The core keeps the semantics (engine, policy, evidence); plugins keep the
  integrations. `plugins/` imports only `pkg/`.
- Changing a `pkg/` interface means updating DESIGN §23 and its
  conformance suite in the same change.
- gRPC adds a proto per interface and an adapter to maintain.

## Alternatives considered
The design did not record the alternatives; these are the reasons as
understood when this record was written.

- **Go `plugin` package (.so):** needs the exact same toolchain and
  dependency versions as the host, does not work on all platforms, and a
  crash takes down the server.
- **WebAssembly:** a good sandbox, but too limited today for plugins that
  start containers or talk to Git hosts.
- **Builtins only:** forces forks for every private integration.
