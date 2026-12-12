# Backlog

Deferred work and known gaps. Every TODO in the code points to an entry here
or to an issue.

| Item | Origin | Notes |
|---|---|---|
| Policy `spec.rules[]` (CEL conditions) | DESIGN §10.3, M1 | Not parsed yet; the schema has no `rules` field. |
| `bloomery apply --prune` | DESIGN §6.2, M1 | Needs a label or file-set marker to know what a prune may delete. |
| Deleting a Pack still used by a project | M1 | Allowed today; the project's chain then skips the pack. Reject or warn. |
| Signed audit checkpoints, no UPDATE/DELETE grant on `audit_log` | DESIGN §20 | M5 with roles and keys. |
| Escaping a literal `${{` in templates | ADR 0005 | No escape syntax yet. |
| Artifact types in `produces` checked against packs | DESIGN §17.3 | Workflow admission does not check `produces` yet. |
| `PauseRun`, `ResumeRun`; `paused` state | DESIGN §7.2, §24 | Not in the M2 work list. `RaiseBudget` and `blocked(budget)` landed in M6, `SubmitForm` in M8. |
| Run input types checked against `spec.inputs[].type` | DESIGN §8.1, M2 | StartRun checks required and unknown inputs only. |
| `WatchRun` polls every 250 ms | M2 | Could use `LISTEN` on run changes instead. |
| Idempotency keys never expire | M2 | `idempotency_keys` grows; add a TTL sweep. |
| Separation of duties uses `triggered_by` of the previous node | DESIGN §11.3, M2 | Agent nodes record who ran them from M3 (`runBy`); revisit then. |
| Error branches (`onError`) instead of failing the run | M2 | A failed node fails the run in v0.1. |
| Node policy violation at task creation fails the node | DESIGN §10.3, M2 | DESIGN says `blocked(policy)` until unblocked; not implemented. |
| `process` sandbox applies no rlimits and no read-only mounts | DESIGN §13.2, M3 | Dev/test only and recorded as `isolation: process`; DESIGN lists rlimits. Add `ulimit` wrapping or drop the claim. |
| Runner labels and per-project pools | DESIGN §12.2, M3 | Planned: see "Runner pools and placement" under Design review gaps. |
| Verify loop ignores the budget | DESIGN §17.1, M4 | Fix rounds stop at `maxFixRounds` only. Since M6 a LiteLLM key caps spend inside the task (`max_budget`), but the runner does not stop the loop when the budget runs out, and harness-reported cost is only checked between visits. |
| Agent outputs validated against `outputsSchema` | DESIGN §15.3 | The runner reads `.bloomery/outputs.json` without a schema check. |
| Repo mirror cache is never pruned | M3 | `cacheDir/repos` grows with each repository URL. |
| Presigned artifact uploads and streamed logs | DESIGN §12.2, M3 | v0.1: unary `StreamLogs` (4 MiB per task), `UploadArtifact` up to 8 MiB inline. |
| Docker sandbox ignores `diskMB` | DESIGN §13.2, M4 | tmpfs sizes are fixed per config; the workspace bind mount has no quota. |
| Egress for non-HTTP protocols | DESIGN §13.3, M4 | The proxy speaks HTTP CONNECT and plain HTTP only; SSH to `git` needs a CONNECT-capable client or an HTTPS remote. |
| Built template images are never pruned | ADR 0017, M4 | `localhost/bloomery-template:*` accumulates per distinct setup. |
| Pin the checkpoint key outside the database | DESIGN §20, M5 | `audit verify` trusts `server_keys`; push checkpoints to WORM storage through an EventSink (M6) and verify against a pinned key. |
| Task attestations for server-run actions | ADR 0006, M5 | open-mr has none; its merge request is a run-attestation subject. |
| Deduplicate retried inbound webhooks | DESIGN §21, M6 | A provider retrying a webhook creates a second signal; key signals on the provider's delivery id once a real verifier exists (GitLab, M7). |
| GenAI span attributes and OTel metrics | DESIGN §22.1, M6 | Traces are done; model/token attributes on harness spans and the metrics list (task counts, lease wait, error rates) are not. |
| Revoke gateway keys of expired leases | DESIGN §16.1, M6 | Keys are revoked on CompleteTask and on re-lease; a task that is never re-leased (run canceled) keeps its key until its TTL. Revoke from the lease sweeper. |
| Prune dispatched outbox rows and old deliveries | DESIGN §21, M6 | `outbox` and `webhook_deliveries` grow forever; add a retention job. |
| Run-level budget raise from the CLI inbox list | DESIGN §16.2, M6 | `raise-budget` without `--node` raises the run ceiling, but the inbox only lists nodes blocked on budget, not runs. |
| Delete foreach child branches after integration | ADR 0020, M7 | Child branches stay in the repository after a successful integrate. |
| `integrate.onConflict: agentFix` | DESIGN §18.1 | Planned: see "`agentFix` for integrate conflicts" under Consistency across parallel agents. |
| `onBaseMoved: rebase` | DESIGN §18.1, ADR 0020 | Rebase the run branch onto the moved default branch before integrating or opening an MR. |
| OIDC group → job role mapping | ADR 0021, M8 | Planned: see "Roles from IdP groups, then SCIM" under Design review gaps. |
| Browser end-to-end tests for the UI | M8 | The UI was checked by hand in a browser (PROGRESS M8); unit tests cover its pure logic and Go tests cover the API it calls. Add Playwright runs against `bloomery dev --demo`. |
| Merged-MR events from `scm-local` | ADR 0022, M8 | Only GitLab reports merges, so `costPerAccepted` stays unset with the local SCM. |
| `TemplateBuilder` and `Attacher` over gRPC | ADR 0023, M9 | External sandbox providers get setup run in every sandbox and no helper services. |
| Out-of-process artifact stores, event sinks, actions, data providers | ADR 0023, M9 | Builtin-only in v0.1. |
| Keyless cosign (Fulcio + Rekor) and the bundle/referrers signature format | ADR 0024, M9 | Only the classic `sha256-<hex>.sig` tag with a public key is verified. |
| Runners install plugins from `PluginInstall` resources | ADR 0024, M9 | Runners declare OCI plugins in runner.yaml today. |
| Reload `PluginInstall` without a server restart | ADR 0024, M9 | Installs are read at start. |
| Run the compose profile end to end in CI | M9 | CI builds the image and validates the compose file; the stack itself was not started (no container runtime on the development machine). |
| Revoke SCM tokens when the task finishes | DESIGN §28, M9 | Tokens expire on their own (GitLab: next day). Needs `scm.Provider.RevokeToken`, called on CompleteTask and lease expiry. |
| Windows binaries | M9 | `sandbox-process` uses Unix process groups (`Setpgid`); release targets linux and darwin only. |
| Node progress in the runs list | UI redesign | `ListRuns` returns runs without nodes, so the Runs table cannot show per-node progress segments; add a compact node-status summary to the list response. |
| Server-side metric time series | DESIGN §22.2, UI redesign | Metrics charts (runs per day, lead time, per workflow) are computed in the browser from the latest 500 runs; add a bucketed series to `ProcessMetrics`, plus where lead time goes (agents, people, CI, budget). |
| Live log of the selected node in the graph view | UI redesign | Logs live in the Tasks tab; the graph's node panel could tail the node's current task. |

## Design review gaps (2026-12-12)

Found by checking the code against DESIGN, in the order to fix them. Each
needs its ADR first, except where noted.

| Item | Priority | Notes |
|---|---|---|
| Runner pools and placement | P1 | Every task is queued in pool `default`: `InsertTask` (internal/store/queries/runs.sql:63) never sets `tasks.pool`, so a runner joined with `runner-token create --pool X` never gets work, and `NextQueuedTask` (runners.sql:39) ignores runner labels. The `RunnerPool` kind (pkg/resource/kinds.go:39, `labels`, `allowedProjects`) is never used, and no policy field constrains placement. A task cannot be kept in a network zone or region. Plan: `RunnerPool` resources become real (a join token must name one; `allowedProjects` checked); a node or SandboxTemplate field `runsOn: {pool, labels}` and policy `runner.allowedPools` (subset) and `runner.requiredLabels` (superset), frozen in the snapshot and JobSpec; Apply sets `tasks.pool` and `tasks.req_labels`, and the lease query requires `req_labels <@ runner.labels`. ADR and DESIGN §12.2. |
| Roles from IdP groups, then SCIM | P1 | Only `usernameClaim` is read from the ID token (internal/authn/web.go:224); roles are lists of user names (`Project.spec.jobRoles`, members, owners, approvers, admins). Plan: a configurable `groupsClaim` read at login into the session; `Subject.Groups`; every principal list accepts `group:<name>`, as Skill owners already accept `unit:` and `project:` (internal/resource/skills.go `isOwner`); evaluated in `authz.Evaluate`. Then SCIM to deprovision users and revoke their tokens. Replaces the two OIDC rows above. ADR. |
| `subflow` node | P1 | DESIGN §8.2 lists it for v0.2 but it was in no plan; the node type enum has no `subflow` (pkg/resource/specs.go:227). Groundwork exists: `runs.parent_run_id` (migrations/0003_runtime.sql:21) and cost roll-up along the parent chain (internal/runnerapi/complete.go `rollUpCost`). Plan: `subflow: {workflow, inputs}`; the child run is created in the transaction that starts the node, with its own frozen snapshot, as the parent's principal; the parent's budget caps it; cancelling the parent cancels it; its outputs become the node's outputs; depth at most 3. ADR. |
| Postgres behind a transaction-mode pooler | P2 | Three things break behind PgBouncer in transaction mode, and the guides say nothing: migrations take a session advisory lock (internal/store/migrate.go:92), so concurrent replicas are not serialized; pgx's default statement cache needs prepared statements; LISTEN on the listener's own connection (internal/store/store.go:82, same URL) succeeds but gets no notifications, and a listener that stops is never restarted (internal/engine/worker.go:99; the 1 s poll keeps the engine correct). Plan: say in the operations guide that the server needs a direct or session-mode connection; optional `database.directUrl` for migrations and the listener; a `database.pooler: transaction` setting that switches pgx to `QueryExecModeExec`; restart the listener with backoff. No ADR; a line in DESIGN §9.2. |
| Artifacts in the Inbox for non-developers | P2 | `GetArtifact` already lets anyone who can read the run open an artifact up to 8 MiB (internal/runs/artifacts.go:51), but the run page shows it as raw text (web/src/pages/RunTabs.tsx:162) and the Inbox approval item shows none (web/src/pages/Inbox.tsx `Item`), so a BA or PO approving a spec has to open the run and read raw Markdown. Plan: list the artifacts of the nodes before a human node in its Inbox item; render Markdown safely (no raw HTML). Later: the files the run changed, through the SCM plugin. No ADR. |

## Consistency across parallel agents (2026-12-12)

From a second review: several agents building stories of one feature in
parallel each pass their own checks yet duplicate helpers, drift from the
project's patterns, or loosen the checks themselves. Goal: consistency as
a checked property. Listed in fix order; most need an ADR first.

| Item | Priority | Notes |
|---|---|---|
| Protected paths: what is left | P3 | ADR 0040 is built. Left: posting protected-change reviews to chat (ADR 0037 only posts human nodes; a foreach item needs `key[index]` in the buttons); sending a rejection back to the agent as feedback instead of failing the run. |
| Verify the integrated branch | P1 | The integrate task only merges and pushes (runner/integrate.go:31); `verify.requiredChecks` never runs on the merged result, so stories that pass alone can break together. Plan: `integrate: {verify: true}` runs the project's verify commands and required checks after the last merge and before the push; on failure nothing is pushed and the report goes into the attestation; policy `verify.afterIntegrate` (stickyTrue) lets an org require it. Short ADR. |
| Changed files from the trusted side | P1 | The runner already lists changes with git outside the sandbox (runner/workspace.go:198) but only for protected paths; neither the task result nor the attestation (pkg/evidence/statement.go:84) carries them, and CEL `nodes[k]` has no `changes`. Plan: the runner reports `changes: {files, added, deleted, truncated}` against the node's base, attested; CEL exposes `nodes['x'].changes` with a glob helper, so a gate can send `core/ledger/**` to an SA review. Complements CODEOWNERS at merge-request time. ADR. |
| `agentFix` for integrate conflicts | P1 | Only `onConflict: fail` exists (runner/integrate.go:34). Sequential merges of parallel stories conflict whenever two touch a shared file (routes, wiring, enums, changelog, lockfiles). Plan: on a conflict the integrate task runs an agent with a fixed prompt and the conflicting files, then verify; bounded rounds; protected paths still apply; recorded in the attestation. Replaces the `agentFix` row above; `onBaseMoved: rebase` stays P2. ADR. |
| Check rules shipped in the Pack | P2 | Verify commands come from the Project, but the rule files they read (lint config, architecture rules, duplication thresholds) live in the repository the agent edits. Plan: Pack `checks`, a bundle pinned by digest like Skills, mounted read-only at a fixed path (`sandbox.Mount.ReadOnly` exists, pkg/plugin/sandbox/sandbox.go:150; the process sandbox must refuse such JobSpecs); changed only by a pack upgrade its owner approves; frozen in the snapshot so each run records which rules checked it. Pairs with "Verify in a fresh sandbox". ADR. |
| Lessons every run sees | P2 | An approved lesson reaches only nodes that query for it (`context.knowledge`, pkg/resource/specs.go:287, lexical retrieval) or search on demand. Plan: query mode `all` for a lessons source (every approved lesson in scope, capped in bytes, pinned in the attestation); default `context.knowledge` from Pack or Workflow; a lesson may carry a proposed check that, once approved, becomes a change to the project's verify or the pack's checks, never applied automatically. Extends ADR 0026. |
| Reference pack for consistent delivery | P2 | Foreach children already start from the run branch head (internal/engine/reconcile_jobspec.go:53, runner/workspace.go:148), so a sequential foundation step that writes shared interfaces and helpers is seen by every story; only `speckit-lite` ships. Plan: `examples/packs/consistent-delivery`: design (shared pieces and stories) → foundation → foreach stories → integrate with verify → consolidate (duplicate detector plus an agent that merges duplicates) → test → CI → merge request, with a "reuse before you write" Skill, required checks (lint, architecture rules, duplication) and a weekly `architecture-health` schedule (dependency cycles, module size, duplication; report or clean-up MR). After the P1 items. |
| Guide: keeping many agents consistent | P3 | en and vi, in the sidebar: the reference pack's pattern, protected paths, pack checks, lessons. Write it once the P1 items exist, so it describes what Bloomery enforces. |
| Shared board between parallel stories | P3 | Not planned for v0.2. A board that one sandbox writes and another reads is a new cross-task channel (prompt injection between agents, results that depend on scheduling). If ever built: server-brokered, append-only, structured entries only, within one run, attested. |

## Real-world risks (2026-12-12)

From incidents and studies reported in 2026, checked against the code. In
fix order; most need an ADR first.

| Item | Priority | Notes |
|---|---|---|
| Runs from issues: provenance and tighter policy | P1 | Issue title, body, author and labels are rendered into run inputs by the trigger templates (internal/runs/issues.go:221) and reach prompts like any input. ADR 0029 accepts the risk, and egress, budgets and gates contain it, but the run does not record where it came from and policy cannot treat issue-started runs differently. Plan: record the run's source (`manual`, `schedule`, `issue:<provider>`, `tracker`) in the run, its snapshot and the run attestation; a policy layer keyed by source, merged as the tightest layer, so an organization can require for issue-started runs e.g. `knowledge.maxClassification: internal`, no MCP servers, no extra egress and a human node before a merge request; mark issue-sourced inputs so prompts put them in an untrusted-content block (defence in depth, not a guarantee). ADR. |
| Secret scan of the base checkout | P2 | Only the files a task changed are scanned (runner/secretscan.go:161), after the agent; secrets already in the repository reach the agent unchecked. Egress is closed by default, but tokens for allowed hosts (SCM, registries) would still work. Plan: scan the base checkout before the sandbox starts (cached per base commit on the runner); policy `scan.onBaseSecret: warn \| fail` (ordered); `baseSecretScan` in the attestation, never the secret. Short ADR extending 0032. |
| AI inventory report | P2 | Task attestations already record harness and version, model, Skills with digests, knowledge read and MCP calls (pkg/evidence/statement.go:84); Skill and McpServer approvals are audited. No report, and the model's provider is not recorded per task. Plan: `bloomery report inventory --since --until [--project] -o csv\|json` listing harnesses, models with their provider (added to the attestation from the gateway), Skills and MCP servers with digests, who approved them and when, by project and period, for registers such as DORA's ICT third-party register. Read-only. |
| Reviewer attention | P2 | `approvals` records user, decision, comment, time and role; metrics only has the project's median approval wait (internal/metrics/metrics.go:42). Plan: per-approver metrics (time to decide, approvals without comment, reject rate, approvals in quick succession) in the Metrics page and OpenTelemetry, for org admins only, to calibrate the process, not to rank people; policy `approval.minReviewSeconds` (floor) and `approval.commentRequired` (stickyTrue), refusing a decision that is too quick or has no comment. ADR for the policy fields. |
| Holdout checks | P2 | The agent sees every test in its workspace; protected paths stop editing, not fitting to them. Plan: a QA-owned holdout bundle pinned by digest, mounted only in the fresh verify sandbox after the agent's last round and never in the agent's; only pass/fail and counts go into the attestation, never output the agent could learn from. Needs "Verify in a fresh sandbox" and "Check rules shipped in the Pack" first. ADR. |
| Example: dependencies through an internal registry | P3 | Docs only. Possible today: `sandbox.egressAllow` limited to a registry proxy, and lockfiles (`go.sum`, `**/package-lock.json`, `**/pnpm-lock.yaml`, `poetry.lock`) in policy `verify.protectedPaths` with `onProtectedChange: review`, so every new dependency waits for review with its diff (ADR 0040). Ship it in examples/ and the policies guide. Checking that a package exists comes later. |

## Enterprise readiness (v0.2+)

Gaps found by comparing v0.1 with what enterprises adopting coding agents
ask for (2026-12). Priority: **P1** blocks most enterprise pilots, **P2**
expected within the first months, **P3** later or for specific sectors.

| Item | Priority | Notes |
|---|---|---|
| Skill and MCP registry: what is left | P1 | ADR 0025 steps A–C, the Skills UI, group owners, shadow checks and bundle file view are done. Left: OCI/git sources; for MCP servers: stdio servers as pinned images (McpServer review done, ADR 0027) (gateway, pins and the pin-mismatch audit event done). |
| AGENTS.md for agents that read another file | P2 | ADR 0008. AGENTS.md sits in the workspace, but Claude Code reads `CLAUDE.md`. The claude-code harness could pass AGENTS.md (for example with `--append-system-prompt`) when the repository has no CLAUDE.md. |
| Verify in a fresh sandbox | P1 | Checks run in the agent's own sandbox (security review gap 5), so the agent can influence them. After the fix loop passes, run the checks once more in a new sandbox built from the task's commit (no ignored files, no leftover processes, setup and data plan again, no MCP gateway) and make that run the report the attestation covers. Needs an ADR: the cost of a second setup (dependency caches, templates), the time budget, and what a failure there means for the fix loop. |
| Lessons: what is left | P3 | ADR 0026 steps A–D are built. Not built: opening an approved lesson as a merge request against a skill's repository; listing proposed lessons (digests) in the signed task attestation, so their origin does not rest on the server's record; editing a lesson before approving it. |
| Knowledge sources: retrieval quality and reach | P2 | Per-document ACLs mirrored from the source (needs groups from OIDC); vector search with pgvector and embeddings through the gateway (hybrid ranking), then an `Index` interface for OpenSearch and similar; a Confluence connector; out-of-process connectors (gRPC adapter); sources in the UI. |
| Run triggers: more events | P2 | Issue labels and comments (ADR 0029) and project schedules (ADR 0036) start runs. Still missing: issue assignment, MR comment commands, GitLab issue and note hooks, a generic inbound webhook. |
| Schedules in the UI | P3 | `bloomery schedule list` exists only in the CLI; show schedules with their next slot and last outcome on the project page. |
| Jira transitions | P2 | Move the ticket through its workflow as the run goes (e.g. In Progress → In Review → Done), configured per project. ADR 0039 only links and comments. |
| GitLab issues as a tracker | P2 | GitLab issues start runs through the SCM provider (ADR 0029) but get no run link or final comment; a `tracker.Provider` for GitLab, or tracker sync for SCM issues, would close the gap. |
| gRPC adapter for `tracker.Provider` | P3 | Trackers are builtin only (ADR 0039), like chat. An adapter would let Linear, Azure Boards, ServiceNow ship as external plugins. |
| Chat: Teams, other notifications | P2 | Slack approvals shipped (ADR 0037). Left: a Microsoft Teams and Google Chat provider, a gRPC adapter for external chat plugins, and other notices in the channel (a failed run, a blocked budget, a rejected schedule), which event sinks carry today. |
| Secret stores: AWS and GCP, lease renewal | P2 | ADR 0038 shipped `vault` and `file` (CSI driver covers the clouds meanwhile). Left: native `aws-secretsmanager` and `gcp-secretmanager` stores (with their workload identities), renewing and revoking Vault leases instead of re-reading, and rotation for out-of-process plugins without a restart. |
| Personal data in agent output | P2 | Pattern rules are unreliable for names, emails and customer records (ADR 0032). Needs data classification on projects first. |
| Feed secret findings back to the agent | P3 | ADR 0032 fails the task. A fix round that names `path:line (rule)` without the value would save a re-run; decide whether that is acceptable. |
| Data classification on projects | P2 | `Project.spec.classification` drives policy: which models (self-hosted only for confidential code), which egress, which knowledge sources. Needed for data residency rules. |
| Periodic budgets and chargeback | P2 | Budgets are per run and node. Add monthly ceilings per unit and project, alerts at thresholds, and a cost report by unit, project, workflow and model for chargeback. Cost per merged merge request already exists (`CostPerAccepted`, by project, workflow and pack); add cost per foreach item and an export. |
| Retention, legal hold and SIEM export | P2 | No retention for logs, artifacts, evidence or audit. Per-scope retention policies, legal hold on a run, and a documented audit/event export (OTel logs or syslog/CEF through an EventSink). |
| Kubernetes sandbox and Helm chart | P2 | One Pod per task (no Docker socket on nodes), RuntimeClass for Kata; Helm chart for server and runners (DESIGN §30). |
| Bitbucket, Azure DevOps SCMs | P2 | Common in enterprises. GitHub shipped (ADR 0028). |
| Agent and workflow evaluation | P2 | Compare models, skills and workflow versions on acceptance rate, rework and cost; run Pack eval suites before rolling a skill or model out. |
| Air-gapped installation | P3 | DESIGN Q2. Offline bundle of images, plugins and embedded Postgres; no outbound calls at start. |
| Compliance reports | P3 | Exportable report per period: runs, approvals, policy exceptions, evidence verification status, mapped to ISO 27001 / SOC 2 controls (DESIGN Q1). |


## Ecosystem and adoption (v0.2+)

What would let many teams adopt Bloomery, from a survey of open-source agent
tools (2026-12). Developer-centric orchestrators (OpenHands, Paseo, Orca)
run many agents in parallel for one person; Bloomery's niche is a governed
process for an organization. Adoption therefore hinges on running the
agents people already use, on GitHub, and on ready-made processes.

Order of work (2026-12-12), from what comparable tools offer and what
developer surveys name as deal-breakers. OpenHands, OneUptime and GitHub's
Copilot agent all start work from a GitHub issue label, comment or
assignment; setup friction is the most cited reason developers drop a
tool, with "one command, under five minutes" as the bar.

1. **First five minutes.** Publish a release (the pipeline exists; no tag
   has been pushed), a checksum-verifying install script, a quickstart that
   starts from the binary, and the community files GitHub surfaces
   (contributing, security, code of conduct, issue and PR templates).
2. **GitHub SCM and GitHub App** (provider done, ADR 0028), then a label or
   comment trigger, which needs its own ADR: it adds a trigger concept to
   the core.
3. **Declarative `cli` harness** (done, ADR 0030), then Codex and
   OpenCode, so the first real run uses the agent people already have.
4. **Starter packs** for issue → PR and dependency upgrades, run against a
   real repository in the quickstart (done: workflows in packs, ADR 0031;
   `examples/starters/`).
5. **Docs site** with a recorded demo and a comparison page.

| Item | Priority | Notes |
|---|---|---|
| Verify the example `cli` profiles against real CLIs | P1 | ADR 0030 shipped profiles for Codex, Gemini CLI and Aider written from their docs and tested against a fake CLI. Run each with the real CLI behind the `realagent` tag, fix what differs, and add OpenCode, goose and Copilot CLI profiles once their headless output is checked. Gemini's JSON reports tokens per model under dynamic keys; reading it needs a path wildcard or a dedicated harness. |
| First-class Codex and OpenCode harnesses | P1 | The two largest open agent CLIs; the `cli` profile (ADR 0030) runs them, but structured outputs (`--output-schema`), a tool allowlist mapped from policy and cost need more than a profile. A5 lists Codex and goose for v0.2. |
| One webhook URL for a GitHub App | P2 | Inbound hooks are routed by project (`/hooks/<provider>/<project>`), so each repository needs its own webhook. Routing an App's single webhook by repository URL would remove that step; it belongs with the trigger ADR, which needs the same lookup. |
| GitLab issue triggers | P2 | ADR 0029 is built for `github`. GitLab's provider still has to map Issue Hook (label added) and Note Hook (issue comment) to `InboundEvent.Issue`; the core needs no change. |
| Check runs with the evidence link | P2 | Post a GitHub check run (or GitLab commit status) on the run's pull request that links its evidence, so reviewers see it in the SCM. |
| Run the starter pack with a real agent | P1 | `examples/starters/` is tested end to end with the `mock` agent only. Run `fix-issue` and `upgrade-deps` with claude-code on real repositories, tune the prompts, and record what they cost. |
| Optional sandbox templates in pack workflows | P2 | A pack workflow that names a `SandboxTemplate` makes every adopting project define one (names resolve from the project, ADR 0031), so the starter pack names none and uses the runner's default; a project needing a toolchain image overrides the workflow. Allow a template name that falls back to the default when the project defines none. |
| Identity links in the UI | P3 | `bloomery identity link|list|unlink` exist only in the CLI; add them to the Tokens page. |
| CI outside the SCM | P2 | GitHub Actions and GitLab CI results reach `wait` nodes (ADR 0035). Jenkins, Buildkite and other CI outside the SCM must call the signal API themselves; add a generic inbound CI webhook (shared secret, `{ref, sha, status}`) so they need no Bloomery token. |
| Starter pack library | P1 | Ship tested packs for common work: fix a bug from an issue, dependency upgrade, raise test coverage, fix a scanner finding (SAST/SCA → MR), framework migration, docs refresh, review an MR. The first run should be a real use case, not the demo. |
| Plugin and pack catalog | P2 | A curated index repository (OCI refs, digests, signatures, conformance status) and `bloomery pack install` / `plugin install` from it; community plugins listed after review. |
| Plugin SDKs for TypeScript and Python | P2 | A2 defers them. Plus `bloomery plugin init` templates and a conformance runner external authors can use in their own CI. |
| Remote sandbox providers | P2 | Besides Kubernetes (enterprise table): E2B, Daytona, Modal for teams without runner hosts. Must keep keys on the runner and egress control. |
| Backstage plugin | P2 | Platform teams (A1) run Backstage: show runs and evidence per component and start workflows from it. |
| Recorded demo | P2 | The docs site and comparison page shipped (ADR 0034). Left: a short recording of a run with a real agent (issue → run → review → PR) for the README and the site home page; needs the real-agent run first. |
| GitOps guides | P3 | `apply -f --prune` with Argo CD or Flux; a Terraform/OpenTofu provider only if asked for. |
| A2A | P3 | A2A 1.0 is stable under the Linux Foundation but production use is uneven. Expose workflows as A2A agents and add an `a2a` node type once demand shows (DESIGN §30 lists A2A). |
| Editor entry point | P3 | A thin VS Code extension to start runs and answer the inbox; the UI itself stays out of the editor (non-goal). |
