# 0017 — Building sandbox templates

- Status: Accepted
- Date: 2026-12-11

## Context
DESIGN §13.4: "the runner builds and caches [templates] by digest". Until M4
the runner ran a template's `setup` steps inside every sandbox. Building
needs a provider that has images; the process sandbox has none.

## Decision
- Optional interface `sandbox.TemplateBuilder.BuildTemplate(ctx, TemplateSpec,
  log) (TemplateRef, error)` in `pkg/plugin/sandbox`. The runner calls it when
  the provider implements it and the JobSpec names an image, and then skips
  the per-sandbox setup.
- The docker provider writes a Containerfile (`FROM <image>`, one exec-form
  `RUN ["sh","-c",step]` per step), builds it with the CLI and tags it
  `localhost/bloomery-template:<first 24 hex of sha256(format, image, steps)>`.
  The template name is not part of the key. An existing tag is reused;
  builds of the same key are serialized within a runner. No setup steps means
  the base image itself.
- Build output goes to the task log. Builds use the runtime's default network:
  setup comes from a SandboxTemplate resource (admin configuration), not from
  the agent, and typically downloads packages.
- Semantics differ by provider: built templates run setup once without the
  workspace; the process sandbox runs it per task in the workspace. Setup
  steps must not depend on repository files.

## Consequences
- Conformance builds a template, checks the cache hit returns the same ref,
  that a sandbox from it sees the baked file, and that other steps give
  another image.
- Templates unused for the runner's `cacheRetention` are removed (ADR 0081).
- The image digest is not yet recorded in evidence (M5).

## Alternatives considered
- Snapshotting a sandbox after setup (`docker commit`): couples the cache to a
  workspace and to whatever the setup left behind.
- Running setup per task everywhere: slow for real dependency installs, which
  is what templates are for.
