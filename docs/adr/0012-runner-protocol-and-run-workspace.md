# 0012 — Runner protocol and run workspace in v0.1

- Status: Accepted
- Date: 2026-12-10

## Context
M3 puts agent and script nodes on runners (DESIGN §12, §18). The design
leaves open where the full JobSpec is built, how a re-leased task avoids a
second commit, who runs `action` nodes, how runners authenticate, and when
the run branch is created.

## Decision
- **JobSpec is built by the reconciler from the snapshot.** At run creation
  the snapshot also freezes the repository (`provider`, `url`,
  `defaultBranch`), `baseCommit`, and every AgentProfile, SandboxTemplate and
  DataPlan the workflow references (nearest visible scope). Changing a
  profile later does not change a running run. `Apply` assigns the task id
  and puts it in the JobSpec before computing `jobspec_digest`. Credentials
  are added at lease time and are not part of the digest.
- **Profiles meet policy at task creation.** The harness must be in
  `agent.allowedHarnesses` and the model in `models.allowed` (when set);
  MCP servers and skills must be in their allowed lists; tools are the
  profile's tools intersected with `agent.allowedTools` (the policy list when
  the profile has none); `maxTurns` is the profile value capped by the
  ceiling; `minIsolation` is the higher of the template's and the policy's.
  A request the policy forbids fails the node (as other runtime policy
  violations do in v0.1; `blocked(policy)` is in the backlog).
- **Run branch:** `bloomery/run-<first 12 hex digits of the run id>` (§18.1).
  `baseCommit` is the head of `defaultBranch` read through the server's SCM
  provider when the run starts. It is only required when the workflow has
  `agent`, `script`, `foreach` or `action` nodes; approval-only workflows need
  no repository. There is no CreateBranch in `SCMProvider`: the first runner
  push creates the branch from `baseCommit`.
- **Action nodes run on the server.** An action worker in the server claims
  `action` tasks, calls the `action.Action` plugin with the project's SCM
  provider, and completes the task through the same path as runners. Runners
  never lease them. `scm.openMergeRequest` also records the MR in the
  `merge_requests` table.
- **Runner identity:** an org-admin creates a single-use join token
  (`AdminService.CreateJoinToken`, default TTL 1 h, stored as sha256). The
  runner generates its Ed25519 key at first start, calls `Register` with the
  join token, public key and capabilities, and receives a runner credential
  (`blr_…`, stored as sha256). Every other `RunnerService` call
  authenticates with that credential. One implicit pool `default` in v0.1.
- **Lease:** `LeaseTask` long-polls up to 30 s and matches harness and
  isolation. Each lease gets a fresh `lease_id`; `Heartbeat` and
  `CompleteTask` must present it, so a runner whose lease expired and was
  handed to another runner cannot complete the task. Leases last 60 s and
  heartbeats extend them. `CompleteTask` is idempotent per lease and checks
  `jobspec_digest`.
- **No duplicate commits:** every commit carries the trailer
  `Bloomery-Task: <taskId>`. Before running, the runner fetches the push
  branch; if its tip carries the trailer for this task (a previous runner
  pushed and died before completing), it skips the work and completes with
  that commit.
- **Logs and artifacts are unary RPCs.** `StreamLogs` sends batches of
  chunks (client streaming needs HTTP/2 end to end; unary passes any proxy),
  stored in `task_logs` up to 4 MiB per task. `UploadArtifact` sends up to
  8 MiB per artifact into the artifact store; presigned uploads come later.
- M3 runs no verify loop and signs nothing (M4, M5). The runner key exists
  from M3 and the runner refuses a key file inside any sandbox mount.
- **`produces` entries resolve at task creation.** The snapshot freezes the
  artifact types of the project's packs. An entry naming one becomes
  `{type, path}` with the type's path; any other entry is itself a
  workspace-relative path (`{type: path, path: path}`). The runner uploads
  each path after the commit and fails the task when one is missing. The
  content contract (`requiredHeadings`, JSON Schema) is checked from M4.

## Consequences
- Reconcile stays pure and the digest covers everything the runner acts on.
- A runner that dies after pushing costs one fetch, not a duplicate commit.
- Approval-only workflows keep working without a repository.
- Log volume per task is capped; long logs are truncated with a marker.
