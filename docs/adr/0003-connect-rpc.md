# 0003 — Connect RPC for the API and runner protocol

- Status: Accepted
- Date: 2026-12-10

## Context
The API serves the CLI, the web UI, CI scripts and runners. Browsers need
something that works without a gRPC proxy; scripts want plain JSON over
HTTP; runners and plugins benefit from typed, streaming RPC.

## Decision
Define every API in protobuf (`proto/bloomery/v1/`), managed with `buf`, and
serve it with Connect (`connectrpc.com/connect`). One handler answers
Connect, gRPC (over h2c or TLS) and gRPC-Web; every RPC is also callable as
`POST /<package>.<Service>/<Method>` with a JSON body. Go and TypeScript
clients are generated into `gen/`, which is committed and never edited.

## Consequences
- `curl` works against any RPC; the UI uses a generated TS client directly.
- Plain `net/http` server; no gateway or Envoy needed.
- Proto evolution rules apply: add fields only, never renumber.
- The TS plugin runs as a buf remote plugin, so `make generate` needs network.

## Alternatives considered
- grpc-go + grpc-gateway: two stacks and an extra mapping layer for JSON.
- Hand-written REST/OpenAPI: no streaming, and types drift between server and clients.
