# Changelog

All notable changes to Bloomery. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org/). APIs are `v1alpha1` until 1.0
and may change between minor versions.

## [0.1.0] — unreleased

First release: milestones M0–M9 of `docs/en/IMPLEMENTATION_PLAN.md`.
Details and self-checks per milestone are in `docs/PROGRESS.md`.

### Control plane
- Kubernetes-style resources (Organization, Unit, Project, Policy, Pack,
  Workflow, AgentProfile, SandboxTemplate, DataPlan, PluginInstall…) with
  generations, immutable revisions and an admission pipeline (schema, CEL,
  authorization, policy). `bloomery apply -f`, `get`, `delete`.
- Layered policy (Organization → Unit → Pack → Project → Workflow → Node)
  with per-field merge operators; `mandatory` only tightens and violations
  are rejected at admission. `bloomery policy explain`.
- Engine as a pure reconciler: agent, script, gate, human, wait, foreach and
  action nodes; bounded loops; immutable run snapshots; crash-safe wakeups
  in PostgreSQL.
- Sequential integration of foreach branches; waiting on CI signals;
  merge requests on GitLab or local repositories.
- Budgets per run and node, blocked runs raised by project owners; one
  capped model key per task through LiteLLM.
- Hash-chained, append-only audit log with signed checkpoints.
- Events as CloudEvents to HMAC-signed webhooks with retries; inbound SCM
  webhooks mapped to signals, with replay protection.
- Process metrics (lead time, autonomy, rework) and a web UI: runs, run
  graph, inbox, metrics, runners, resources. OIDC sign-in, sessions,
  personal API tokens.

### Runners and sandboxes
- Outbound-only runner daemon: long-poll leases, Ed25519-bound credentials,
  revocation.
- Process and Docker/Podman sandboxes; egress blocked by default with an
  allowlist proxy.
- Mock and Claude Code harnesses; self-verification loop with fix rounds,
  protected paths and artifact contracts.
- in-toto/DSSE attestations signed by the runner outside the sandbox;
  evidence bundles verifiable offline (`bloomery verify`).

### Plugins
- Out-of-process plugins over gRPC for sandbox, harness, scm, signer and
  gateway; OCI packaging with cosign signatures (`bloomery plugin push`,
  `plugin verify`, `PluginInstall`).
- S3-compatible artifact store.
- Conformance suites for every interface; builtins and the sample external
  plugin pass them.

### Operations
- `bloomery dev` (embedded PostgreSQL) and `bloomery demo`.
- Docker Compose profile with PostgreSQL, LiteLLM and MinIO.
- User guides in English and Vietnamese; security review; performance
  measurements (200 concurrent tasks on one PostgreSQL).

### Known limitations
- Windows is not supported.
- SCM tokens expire rather than being revoked when a task finishes.
- No microVM sandbox; the process sandbox is for development only.
- See `docs/BACKLOG.md`.
