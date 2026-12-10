# 0001 — Go for the core, a single binary

- Status: Accepted
- Date: 2026-12-10

## Context
Bloomery has a server, a runner daemon, a CLI and a local dev mode. Its first
users are platform teams that self-host (DESIGN §2, A1): installation and
upgrades must be simple, and the runner must be easy to drop onto Linux hosts.

## Decision
Write the core in Go (≥ 1.25) and ship one `bloomery` binary whose
subcommands (`server`, `runner`, `dev`, `migrate`, …) cover every role.
Migrations and the web UI are embedded in it.

## Consequences
- One artifact to build, sign and distribute; no runtime to install.
- Strong ecosystem for what we need: pgx, Connect, CEL, go-plugin, OTel.
- Plugin SDK starts in Go; TS/Python SDKs come later over gRPC.
- The binary carries server-only dependencies onto runner hosts too (accepted).
- The `go` directive tracks what dependencies require (currently 1.26, since
  connect v1.21 needs it); the design's floor of 1.25 still holds.

## Alternatives considered
- Rust: stronger guarantees, slower iteration and a smaller ecosystem for this domain.
- TypeScript/Node: matches the UI, but a runtime on every runner host and weaker fit for sandboxes.
- Separate server/runner/CLI binaries: more release work for little gain at v0.1 scale.
