# Changelog

All notable changes to Bloomery. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[Semantic Versioning](https://semver.org/). APIs are `v1alpha1` until 1.0
and may change between minor versions.

## [Unreleased]

### Added
- Runner cache retention (ADR 0081): repository mirrors and built sandbox
  template images no task used for `cacheRetention` (runner.yaml, default
  30 days, negative keeps them) are removed at start and hourly. They used
  to pile up forever.
- Optional sandbox templates (ADR 0079): an `agent` or `script` node with
  `sandboxOptional: true` runs in the runner's default sandbox when the
  project sees no `SandboxTemplate` of that name, with a warning in the
  run's snapshot, instead of the run being refused. The agents of the
  `starter` (1.2.0) and `starter-quality` (1.1.0) packs name `toolchain`
  this way, so a project gets its toolchain image with one
  SandboxTemplate instead of copying the workflow.
- Skill sources (ADR 0076): a Skill may name `spec.source` (`git: {url,
  commit, path}` with a full commit id, or `oci: registry/repo:tag`), and
  the server fetches it when the Skill is applied, refuses a bundle whose
  digest is not `spec.digest`, and records where it came from; admission
  accepts a source only if the server fetched that digest from it.
  server.yaml `skills.sources` lists the allowed hosts and binds
  credentials (secret names) to them. The snapshot, the JobSpec, the task
  attestation, `bloomery skill list` and the AI inventory (new `source`
  column, last in the CSV) show the source. See
  [publishing from git or a registry](docs/en/guide/skills.md#publishing-from-git-or-a-registry).
- stdio MCP servers as images (ADR 0076): a stdio McpServer may name an
  `image` pinned by digest, with `env` and its own `egress`; the review
  covers image, command, env and egress, and `toolPins` apply. The runner
  starts it as a hardened helper container next to the sandbox (docker
  sandbox; new optional `sandbox.StdioAttacher`), with credentials from
  runner.yaml `mcpServers.<name>.envFromSecrets`, and the agent reaches it
  through the MCP gateway. Sandboxes that cannot run helpers fail the task
  as `unsupported`. `bloomery mcp pin --image <ref> [-- args]` prints its
  pins; the attestation and AI inventory name the image.
- Starter pack library (ADR 0075): `starter` 1.1.0 adds `refresh-docs`
  and `migrate-framework` (plan, approval, build), and two new packs,
  `starter-quality` (`raise-test-coverage`, `fix-scanner-finding`, which
  require the project's `coverage` and `scan` checks) and `starter-review`
  (`review-mr`, findings as structured outputs posted with `scm.comment`
  after a reviewer confirms). Each ran end to end with a real agent in
  `examples/real-run/starters` ($0.018 to $0.082 a run). See
  [The starter pack](docs/en/guide/packs.md#the-starter-pack).
- `codex` and `opencode` harnesses (ADR 0074), checked against Codex
  0.177.4 and OpenCode 1.19.6: `allowedTools` enforced (a PreToolUse hook
  in Codex, `permission` rules with Bash command patterns in OpenCode) or
  refused, the node's `outputsSchema` used (`--output-schema` in Codex),
  gateway models described with context window and prices so the cost is
  reported, skills, MCP servers and resume. New `harness.Config` field
  `OutputsSchema` (`outputs_schema_json` over gRPC) and shared helpers in
  `pkg/plugin/harness/harnesskit`. See
  [Codex and OpenCode](docs/en/guide/plugins.md#codex-and-opencode).
- The starter pack with a real agent: `examples/real-run/starters` runs
  `fix-issue` on a small Python project and `upgrade-deps` on a small Go
  project whose internal modules come from an offline module proxy,
  behind LiteLLM, with the sandbox reaching only the gateway (and, for
  the Go project, the proxy). The pack (now 1.0.1) asks `upgrade-deps`
  to look for major versions published under a new name, such as Go's
  `/v2` module paths, which the first real run missed.
- Retention (ADR 0071): every server process deletes, hourly and in
  batches, event deliveries finished more than `retention.events` ago
  (default 30 days), dispatched outbox rows with no delivery left, and
  idempotency keys older than `retention.idempotencyKeys` (default 7
  days). Pending deliveries, undispatched events and the audit log are
  never deleted; a negative duration keeps rows forever. Migration 0036
  adds the indexes. See [Retention](docs/en/guide/operations.md#retention).
- `cli` harness profiles checked against the real CLIs (ADR 0072): Codex
  0.177.4, Gemini CLI 0.73.0 and Aider 0.86.2 profiles fixed, and a new
  OpenCode 1.19.6 profile; profile key `files` (fixed settings files under
  the state directory) and MCP format `opencode`;
  `examples/real-run/Containerfile.cli` and `examples/real-run/cli/` run
  them behind LiteLLM; `realagent` tests run each profile against the
  installed CLI.
- Jira transitions (ADR 0064): `Project.spec.tracker.transitions:
  {started, review, succeeded, failed}` moves the ticket a run was started
  from to the named status at each stage, forward only; new
  `tracker.Provider` method `Transition` and error `ErrNoTransition`;
  audit `tracker.transition` and `tracker.transition.skipped`.
- AWS Secrets Manager and GCP Secret Manager stores (ADR 0063):
  `aws-secretsmanager` reads a secret's `AWSCURRENT` version, or another
  with `?versionStage=` or `?versionId=`, with keys from the environment,
  IRSA, EKS Pod Identity, ECS or the instance role; `gcp-secretmanager`
  reads `latest`, a version number or an alias with Application Default
  Credentials (GKE Workload Identity, the metadata server, a credentials
  file). `key` reads a field of a JSON secret, as in `file`. See
  [Secret stores](docs/en/guide/operations.md#secret-stores).
- Approvals in Microsoft Teams (ADR 0062): builtin chat provider `teams`,
  a Bot Framework bot that posts each waiting approval to a Teams channel
  as an Adaptive Card. Approve and Reject are `Action.Execute` buttons;
  Reject, and Approve when a comment is required, open a form in the card
  for the comment. Inbound activities are verified as Bot Connector JWTs
  (issuer, audience, expiry, signature, `serviceUrl`, tenant). People link
  their Entra object id with `bloomery identity link teams` and by sending
  the bot `link <code>`. Setup:
  [Approvals in Microsoft Teams](docs/en/guide/operations.md#approvals-in-microsoft-teams).
- `bitbucket` SCM provider for Bitbucket Cloud (ADR 0061): pull requests,
  comments, branch heads and build statuses (the `bloomery/evidence`
  status included) with a repository, project or workspace access token.
  Webhooks (`/hooks/bitbucket/<project>`, signed with `X-Hub-Signature`)
  map a commit's build statuses, taken together, and merged pull requests
  to the same signals as GitLab and GitHub. No issue triggers: Bitbucket
  Cloud removed its issue tracker. Setup:
  [Connecting Bitbucket Cloud](docs/en/guide/operations.md#connecting-bitbucket-cloud).
- `scm.Token.GitUser` (ADR 0061): a provider names the user name git sends
  its token under over HTTPS (Bitbucket: `x-token-auth`); empty means
  `oauth2` as before. Carried as `SCMToken.git_user` in the plugin
  protocol and `Credentials.scm_token_user` in leases; plugins, servers
  and runners from before keep using `oauth2`.
- Holdout checks (ADR 0058): `Pack.spec.holdout: {digest, run}` and
  `bloomery holdout push`; the runner runs them on an agent task's commit in
  a fresh sandbox after the agent's is gone, keeps only passed or failed,
  and fails the task with `holdout_failed`.
- The evidence status on merge requests (ADR 0060): once a run's
  attestation exists, a `bloomery/evidence` status on each merge
  request's commit (a GitHub check run with an App, a commit status with a
  token, a GitLab external job) passes only when the run succeeded and its
  evidence verifies, and links to the run's Evidence tab
  (`<publicURL>/runs/<id>?tab=evidence`). New `scm.Provider` method
  `SetCommitStatus`; GitHub App installations need `checks: write`.
- Secret scan of the checkout before an agent starts (ADR 0054): policy
  `scan.onBaseSecret` (`off`, `warn` by default, `fail`), findings in the
  task log, `baseSecretScan` in the task attestation.
- AGENTS.md for Claude Code (ADR 0055): with a CLI older than v2.1.281,
  which does not read it itself in Bloomery's sessions, the `claude-code`
  harness imports the repository's `AGENTS.md` from the user-level
  `CLAUDE.md` in its own config directory when the repository has no
  `CLAUDE.md`; newer CLIs read it themselves, so it is not loaded twice.
- GitLab issue triggers (ADR 0056): the `gitlab` SCM provider maps labels
  added to an issue (Issue Hook) and new issue comments (Note Hook),
  confidential ones included, to issue events, so labels and
  `/bloomery run|link` comments start runs and link identities as on
  GitHub; one label change that adds several labels starts every matching
  workflow.
- A generic CI webhook (ADR 0057): Jenkins, Buildkite and other CI outside
  the SCM post a signed `{ref, sha, status}` to `/hooks/ci/<project>` with
  a per-project secret (`Project.spec.ci.webhookSecretEnv`) and no
  Bloomery token; it becomes the same `ci.pipeline.*` signal GitLab and
  GitHub send. The outbound webhook signature moved to `pkg/webhooksig`.
- Schedules in the web UI: a project's page (Resources → Project) lists
  its schedules with workflow, cron and time zone, owner, next slot and
  the latest outcome (the run it started and its status, or why the slot
  was skipped or rejected). `ScheduleFire.run_status` carries the run's
  status, which `bloomery schedule list` now shows too.
- Guide "Keeping many agents consistent" (en, vi): the same starting point,
  instructions and checks for agents working in parallel, the merged
  result, and a policy to start from.
- The consistent-delivery pack (ADR 0053, `examples/packs/consistent-delivery`):
  design → design review → shared foundation → parallel stories merged
  with conflict repair and checks → consolidation of duplicates → CI →
  review → pull request, plus a weekly `architecture-health` workflow;
  requires the `reuse-first` skill and the checks test, lint and
  duplication, with jscpd and file-size rules shipped read-only.
- Lessons every run sees (ADR 0052): a `context.knowledge` entry with
  `all: true` reads every document of its sources (newest first, up to
  32 KiB) instead of searching, and policy `knowledge.required` adds such
  a query to every agent task in scope, so approved lessons reach every
  run.
- Verify in a fresh sandbox (ADR 0051): with policy
  `verify.freshSandbox`, once the fix loop passes the runner checks the
  task's commit again in a new work tree and sandbox (setup and data plan
  again, no MCP gateway) before pushing it; that run is the verify report
  the attestation covers (`freshSandbox: true`). `task.timeoutMinutes`
  now bounds all of a task's sandboxes together.
- Check rules shipped in a pack (ADR 0050): `bloomery check-rules push`
  uploads a directory of rule files, `Pack.spec.checkRules.digest` pins
  it, and every run of a project using the pack mounts the files
  read-only at `/bloomery/check-rules/<pack>` (`$BLOOMERY_CHECK_RULES`)
  for its verify commands. Runs freeze the digest; the JobSpec names it.
- PostgreSQL behind PgBouncer in transaction mode: `database.directUrl`
  (`BLOOMERY_DATABASE_DIRECT_URL`) gives the engine's listener a direct
  connection. The listener checks at start that it receives what the pool
  notifies and the server exits with an error naming `directUrl` if not;
  a listener that drops reconnects with backoff. The operations guide
  covers prepared statements (PgBouncer ≥ 1.21, or
  `default_query_exec_mode=cache_describe`) and migrations. Checked with
  PgBouncer 1.26.
- AI inventory report (ADR 0049): `bloomery report inventory --since
  --until [--project] -o table|csv|json` (`MetricsService.AIInventory`)
  lists the harnesses, models, Skills and MCP servers the signed task
  attestations of a period name, per project, with task and run counts
  and the approvals of each Skill and MCP digest. Task attestations now
  record the model's providers as the gateway routes them
  (`modelProviders`; LiteLLM's `/model_group/info`, carried in the lease)
  and the MCP servers the agent was given by spec digest (`mcpServers`).
  `gateway.Key` gains `Providers`.
- Artifacts in the Inbox: an approval, form or protected-change item lists
  the run's newest artifact at each node and path (`InboxItem.artifacts`),
  and the UI renders Markdown ones in the item, so a BA or PO reads the
  spec where they approve it. Raw HTML is not rendered, unsafe links are
  dropped and images are never loaded. The run page's Artifacts tab
  renders Markdown too. `bloomery inbox list` lists them and the new
  `bloomery run artifact <run> <id>` prints one.
- The runner records Markdown, YAML, JSON, TOML, CSV and text artifacts
  with a fixed media type instead of the host's mime table, which on some
  hosts made a `.md` artifact `application/octet-stream`.
- SCIM provisioning (ADR 0048): with `auth.scim`, the identity provider
  creates, deactivates and deletes users and manages groups under
  `/scim/v2/` with its own bearer token. Pushed memberships grant
  `group:<name>` roles with no expiry. Deactivating or deleting a user
  revokes all their API tokens and sessions, removes their groups, denies
  them every role check whatever the credential, and refuses their
  sign-in. Works with what Okta and Entra ID send.
- Agents resolve integrate conflicts (ADR 0047):
  `integrate.onConflict: agentFix` runs the foreach template's agent once
  per conflicting merge, in the template's sandbox under the foreach's
  policy and budget. The runner then requires no conflict markers, no
  protected-path change and a clean secret scan before committing the
  merge; anything else pushes nothing. `outputs.resolved` and the task
  attestation list the resolved merges.
- Changed files from the trusted side (ADR 0046): the runner lists the
  files a task's commits changed with git outside the sandbox and signs
  them in the task attestation; the server rejects a result that differs.
  CEL sees `nodes['x'].changes` (`files`, `fileCount`, `added`,
  `deleted`, `truncated`) and `touches(changes, glob)`, so a gate can
  route `core/ledger/**` to a review. `bloomery run get`, the API and the
  UI show each node's changes.
- Verify the integrated branch (ADR 0045): `integrate: {verify: true}` on
  a foreach, or policy `verify.afterIntegrate`, runs the project's checks
  on the merged commit in the children's sandbox before the run branch is
  pushed. A failure pushes nothing and fails the foreach with
  `integrate_verify_failed`; the verify report is attested either way.
- Subflows (ADR 0044): a `subflow` node runs another workflow of the
  project as a child run with `with` as its inputs, and takes the child's
  `outputs`, which a workflow now declares as templates rendered when a
  run succeeds. Called workflows are frozen with the calling run; cycles,
  unknown or missing inputs and nesting deeper than three levels are
  refused when it starts. The child runs for the same person from the
  parent's head, within the parent's remaining budget, and is canceled
  with its parent; its costs count on the parent's subflow node. Runs show
  their parent, child runs and outputs in the API, `bloomery run get` and
  the UI.
- Roles from identity provider groups (ADR 0043): `auth.oidc.groupsClaim`
  reads a user's groups at each sign-in (from the ID token, else
  userinfo), and `group:<name>` grants roles wherever a user name goes:
  org and unit admins, project owners, members, viewers and job roles,
  Skill and McpServer owners. Memberships count for
  `auth.oidc.groupsMaxAge` (24h) after the sign-in, for sessions and API
  tokens alike, and every change is audited. `WhoAmI` and the new
  `bloomery whoami` show the caller's groups.
- Runner pools and placement (ADR 0042): `runsOn: {pool, labels}` on a
  project or an agent, script or foreach node places its tasks; a runner
  takes a task only from its own pool and when it declares every label.
  `RunnerPool` resources say which projects may use a pool, a join token
  must name an existing pool, and runs that would use a pool they may not
  are refused. Policy `runner.allowedPools` and `runner.requiredLabels`
  constrain placement. A node waiting for a runner shows the pool and
  labels it waits for.
- Runs started from untrusted content (ADR 0041): every run records its
  source (`manual`, `schedule`, `issue`, `tracker`) in its snapshot, audit
  entry, API and run attestation. A Policy's `whenStartedBy.<source>` adds
  layers for runs from that source only (`policy explain --source`). In
  runs from issues and tickets, inputs are untrusted: agent prompts
  enclose them in `<untrusted-input>` blocks the agent is told to read as
  data, and a script command that reads one fails with
  `untrusted_input_in_script`.
- Protected paths from policy (ADR 0040): policy `verify.protectedPaths`
  adds to each project's list, and `verify.onProtectedChange: review` with
  `verify.protectedReviewRoles` lets a change to a protected file wait for
  one approval per role (Inbox or `bloomery inbox approve`) instead of
  failing the task. The diff is uploaded as artifact `protected-changes`
  and the files are listed in the task attestation.
- Lessons from runs (ADR 0026 step D): an agent node with `lessons`
  may propose lessons in `.bloomery/lessons.json`; they wait for a person
  (`bloomery lesson list|show|approve|reject`, or the Inbox) and, once
  approved, are served by `KnowledgeSource`s with the builtin `lessons`
  connector at their scope.
- Agents search company knowledge on demand (ADR 0026 step C):
  `context.knowledgeSearch` on an agent node gives it the runner's builtin
  `bloomery-knowledge` MCP server (`search`, `get`), checked by the server
  per call with the same rules and listed in the attestation. Policy
  `knowledge.requirePinned` forbids it.
- Agents read company knowledge (ADR 0026 step B): `context.knowledge` on
  an agent node lists queries; the runner resolves them when the task
  starts, as the user who started the run and within the project's and
  the task's policy, writes the passages to `.bloomery/knowledge.md`
  (never committed) and lists the documents read in the signed task
  attestation. See
  [Company knowledge](docs/en/guide/workflows.md#company-knowledge).
- Knowledge sources, step A (ADR 0026): a `KnowledgeSource` resource
  reads Markdown from Git repositories or mounted directories through
  connectors the operator configures (`knowledge.connectors` in
  server.yaml, builtin `git` and `files`), keeps it in Postgres with
  full-text search, and syncs it on an interval. `bloomery knowledge
  search|list|sync` search as a project, with scope visibility,
  `sharedWith` and the new policy fields `knowledge.allowedSources` and
  `knowledge.maxClassification`. Setup:
  [Knowledge sources](docs/en/guide/operations.md#knowledge-sources).
- Jira (ADR 0039): label a ticket or comment `/bloomery run <workflow>`
  to start a workflow as the linked Jira account's Bloomery user; the
  ticket then links the run and its merge requests, and gets one comment
  with the outcome and how to verify the evidence when the run ends.
  Jira Cloud and Data Center, signed webhooks on the same `/hooks/` route.
  New `Project.spec.tracker`, `trackers:` in server.yaml, and plugin
  interface `pkg/plugin/tracker` with conformance tests. Setup:
  [Connecting Jira](docs/en/guide/operations.md#connecting-jira).
- Secret stores (ADR 0038): a `secrets:` block in server.yaml and
  runner.yaml maps the secret names settings use (`tokenEnv`,
  `secretEnv`, `providerKey.env`, …) to HashiCorp Vault (KV, dynamic
  secrets; token, Kubernetes or AppRole login) or to files mounted by a
  Kubernetes secret volume or CSI driver. Values are cached, read again
  after `refresh` or before a lease ends, and kept while the store is
  down; a rotated secret is used without a restart. Unmapped names still
  come from the environment. New plugin interface `pkg/plugin/secrets`
  with conformance tests. Setup:
  [Secret stores](docs/en/guide/operations.md#secret-stores).
- Approvals in Slack (ADR 0037): with `Project.spec.chat` and a `chat:`
  provider in server.yaml, each waiting approval is posted to the
  channel, mentions the linked approvers, and is decided with Approve and
  Reject buttons (a dialog asks for the rejection comment). Decisions pass
  the same checks as the API, only for the visit shown. People link their
  Slack id with `bloomery identity link slack` and `/bloomery link <code>`.
  New plugin interface `pkg/plugin/chat` with conformance tests. Setup:
  [Approvals in Slack](docs/en/guide/operations.md#approvals-in-slack).
- `github` SCM provider (ADR 0028): pull requests, comments and branch
  heads on GitHub or GitHub Enterprise Server, with a token or a GitHub
  App. In App mode a runner's token can only push to one repository for
  an hour. Webhooks (`/hooks/github/<project>`) map completed GitHub
  Actions check suites and merged pull requests to the same signals as
  GitLab. Setup: [Connecting GitHub](docs/en/guide/operations.md#connecting-github).
- Issue triggers (ADR 0029): a workflow with `spec.triggers.issue` starts
  when someone adds its label to a GitHub issue or comments
  `/bloomery run <workflow>`, as the Bloomery user linked to that login,
  with inputs filled from the issue; Bloomery replies on the issue.
  `bloomery identity link|list|unlink` and `IdentityService` manage the
  links, proved by a one-time code posted from the login. New server
  setting `publicURL`.
- `cli` harness (ADR 0030): run any agent CLI with a headless mode from a
  profile in `runner.yaml` (command, argument groups, environment, where
  skills and MCP configuration go, how to read session id and usage).
  Runner setting `harnessPlugins` lets names such as `codex` share it.
  Example profiles for Codex, Gemini CLI and Aider in `examples/harnesses/`.
  See [Using another agent CLI](docs/en/guide/plugins.md#using-another-agent-cli).
- Workflows in packs (ADR 0031): `Pack.spec.workflows` carries whole
  Workflow specs, checked against the pack's roles and policy. A project
  runs them by name unless it defines its own workflow of that name; runs,
  `policy explain` and issue triggers resolve them, and the snapshot
  records `workflowSource: pack/<name>@<version>`. New
  `ResourceService.ListWorkflows`; the UI's Start run dialog uses it and
  shows which pack a workflow comes from.
- Starter pack in `examples/starters/`: `fix-issue` (issue → reviewed pull
  request, startable by labelling a GitHub issue) and `upgrade-deps`, with
  an example project. See [Packs](docs/en/guide/packs.md#the-starter-pack).
- Secret scan before push (ADR 0032): the runner scans every agent and
  script task's change with Betterleaks' default rules; a finding fails the
  task with `secret_detected` and nothing is pushed. Inline allow comments
  are ignored; `Project.spec.verify.secretAllow` lists fixture paths. Task
  attestations record `secretScan`.
- Documentation site built from `docs/` in place with VitePress, in
  English and Vietnamese, with search, the ADRs and a comparison page;
  published to GitHub Pages by `.github/workflows/docs.yml` (ADR 0034).
- Secrets in task logs and verify reports are replaced with `[REDACTED]`
  on the runner before they are sent (ADR 0033).
- Runner setting `providerKey: {env, baseURL}`: the provider key agents use
  with the `passthrough` gateway, which DESIGN §16.1 described but the
  runner could not be given.
- Scheduled runs (ADR 0036): `Project.spec.schedules` starts a workflow
  (the project's own or a pack's) on a cron schedule in a time zone, as
  the member who applied the project. One run per slot across replicas,
  one run at a time per schedule, missed slots not replayed; skipped and
  rejected slots are audited and evented. `bloomery schedule list`
  shows the owner, next slot and last outcome.
- CI results for the run's own commit (ADR 0035): the engine tracks the
  run branch's head (`run.commit`), and a `ci.*` signal for another commit
  no longer satisfies a `wait`. New `failOn` on `wait` nodes fails the
  node on a signal such as `ci.pipeline.failed` instead of waiting for the
  timeout. GitHub Actions results now come from `workflow_run` events,
  taken together per commit (`ciWorkflows` narrows them).
- Reviewer attention (ADR 0059): policy `approval.minReviewSeconds`
  (floor) and `approval.commentRequired` (stickyTrue) refuse an approval
  that comes too soon after the request appeared or has no comment, on
  every path including Slack, whose Approve then asks for the comment;
  per-approver metrics (time to decide, reject rate, approvals without a
  comment or in quick succession) on the Metrics page and
  `MetricsService.ApproverMetrics`, for org-admins only. Nodes record when
  they started waiting for approval, which also corrects the Inbox time
  of protected-change reviews.
- `cli` harness profiles for goose 1.63.0 and GitHub Copilot CLI 1.0.127
  in `examples/harnesses/` (Copilot: resume, skills, MCP; goose: skills),
  each run for real behind LiteLLM, its budget refusal recognised, and
  both installed by `examples/real-run/Containerfile.cli`.

### Changed
- `sandbox.TemplateBuilder` gains `RemoveTemplate` (ADR 0081): Go sandbox
  providers that build templates must implement it.
- Starting a run is refused when a node's `policy`, or a foreach
  template's, violates the layers above it (ADR 0080), for example after a
  higher policy was tightened; such a run used to start and fail at that
  node. Admission now checks foreach templates too. The `blocked(policy)`
  state DESIGN described is dropped: a run's policy is frozen, so nothing
  could have unblocked it.
- Run inputs are checked against their declared types (DESIGN §8.1): a run
  whose input has the wrong type is refused, also when a subflow's `with`
  holds a literal of the wrong type, and a subflow whose rendered `with` has
  one fails with `subflow_failed`; all were let through before.
  `bloomery run start --input` now passes the value of a `string` input as
  it is, so `version=1.4` stays text.
- `scm.IssueEvent.Label` is replaced by `AddedLabels` (ADR 0056): Go SCM
  plugins set the list of labels added. Built plugins keep working: the
  wire keeps `label` beside the new `added_labels`.
- `RunnerPool.spec.labels` is removed (ADR 0042): it was never read, and
  runners declare their own labels. Remove it from RunnerPool manifests.
- Plugin factories take `(ctx, cfg, host plugin.Host)`; plugins read
  their secrets through `host` at each use (ADR 0038). Out-of-process
  plugins rebuild against the new `grpcadapter.Serve` signature; the wire
  protocol is unchanged.
- `Pack.spec.workflows` holds inline workflows (`{name, spec}`) instead of
  file references, which nothing read (ADR 0031).
- The `github` provider needs the **Actions: read** App permission and
  the **Workflow runs** webhook event instead of **Check suites** when
  GitHub Actions is the CI (ADR 0035).

### Fixed
- A task that fails after its agent finished (refused outputs, a secret, a
  protected path, a failed fresh check) reports the agent's usage; its cost
  was lost when no metering gateway recorded it.
- GitLab webhooks are deduplicated by `Idempotency-Key` (GitLab 17.4+)
  instead of `X-Gitlab-Event-UUID`, which webhooks that trigger one
  another share, so a distinct event could be dropped (ADR 0056).
- `outputsSchema` is enforced (DESIGN §15.3): the runner checks the outputs
  of agent and script tasks against it and fails a mismatch with
  `outputs_invalid`, where it only checked for a JSON object. The schema is
  shown to the agent in the system prompt with every harness, not only
  OpenCode. Admission refuses an `outputsSchema`, a `form`, an input's
  `items` or a pack artifact type's `jsonSchema` that is not a valid JSON
  Schema, and no schema may `$ref` a file or URL (`file://` was read
  before).
- A server whose clock was off from Postgres's broke the engine's one
  clock (ADR 0010): immediate wakeups and task leases were stamped with
  the server's clock while the engine claims wakeups and sweeps expired
  leases by the database's. A server ahead held every run it started or
  updated back by the difference and left a dead runner's task leased for
  as long; a server behind ended live leases early. Wakeups, leases and
  heartbeats now use the database's `now()`. Seen with Postgres in a VM
  whose clock had fallen an hour behind after the host slept.
- Found by running the starter pack on open-source repositories (ADR
  0078): staging no longer fails on a repository whose `.gitignore`
  ignores dotfiles (python-tabulate's `.*`), and a `.gitignore` that
  re-includes `.bloomery/` cannot bring the runner's files into the
  commit; the agent's system prompt says that whatever it leaves in the
  working directory is committed unless `.gitignore` excludes it, so it
  cleans up installed dependencies (an agent committed wade's
  `node_modules`).
- The secret scan no longer takes a dependency named
  `*-password`/`*-passwd` with a version (`"parse-passwd": "^1.0.0"` in
  any lockfile with gulp) for a password, backporting Betterleaks' fix
  (ADR 0032); the `secret_detected` error suggests `.gitignore` for files
  that should not be committed.
- The `codex`, `opencode` and `cli` harnesses recognise the model
  gateway's refusal of a spent key, so the node blocks until its owner
  raises the budget instead of the run failing with `harness_failed`
  (ADR 0073). Checked with the real CLIs (Codex, Gemini CLI, OpenCode)
  against a LiteLLM key capped at $0. Aider shows no sign of the refusal.
- A process an agent leaves running in the background can no longer change
  the commit after the runner's checks (ADR 0077). The runner destroys the
  agent's sandbox before the secret scan, the protected-path check and the
  commit, puts the work tree back to the tree the checks ran on, and checks
  protected paths once more on the final tree. An integrate task closes its
  box after an agent resolves a conflict. A sandbox that cannot be stopped
  fails the task with `sandbox_failed`. `sandbox.Sandbox.Destroy` must stop
  detached processes at `container` isolation and above; conformance checks
  it.
- Protected paths no longer match the files the runner and the harness
  write for themselves and never commit: the harness state directory
  (`.bloomery/harness/`, where `claude-code` writes its `CLAUDE.md`),
  `outputs.json`, `knowledge.md` and `lessons.json`. A policy protecting
  `**/*.md` failed every Claude Code task with `protected_path_modified`.
  Staging and the check now share one list. `starter-review` 1.0.1
  protects `**`.
- A task the model gateway stops because its budget is spent blocks the
  node in `blocked(budget)` instead of failing the run (ADR 0073), so the
  project owner can raise the ceiling and the node runs again as a new
  attempt. Until now, hitting the gateway's key cap mid-task failed the
  run; a real run with Claude Code behind LiteLLM showed it. `harness.RunResult`
  gains `BudgetExceeded` (plugin protocol field `budget_exceeded`) and
  `harness.BudgetRefusal`; the `claude-code` harness sets it from the
  CLI's error result, and the runner reports such a task with code
  `budget_exceeded`. Each attempt of a node's task now has its own
  idempotency key (`<run>/<node>/<attempt>`; attempt 1 is unchanged).
- SCM tokens are revoked when their lease ends (ADR 0070). A runner that
  had lost its lease, or finished its task, could keep pushing to the run
  branch until its token expired (GitLab project access tokens: the next
  day; GitHub App installation tokens: an hour). `scm.Provider` gains
  `RevokeToken` and `scm.Token` an `ID` (not a secret; empty when there
  is nothing to revoke), with `SCMToken.id` and an RPC `RevokeToken` for
  external plugins (older plugins return no ID and keep working). `gitlab`
  revokes `projectToken` tokens, `github` the App installation tokens the
  server process minted; configured tokens (GitLab `service` mode, a
  GitHub token, Bitbucket) are not revoked. Each revocable token is
  recorded in `scm_tokens` (never its value) and revoked at
  `CompleteTask`, on a new lease of the task, or by the lease upkeep loop
  (`RunLeaseUpkeep`, formerly `RunGatewayUpkeep`, which now also runs
  without a gateway), retrying failures.
- Every lease's gateway spend is charged (ADR 0069). Only the key of the
  lease that completed a task was read, so spend under a lease that
  expired, or of a task cancelled with its run, never reached the node
  and run costs budgets are checked against; and each new lease's key
  was capped at the whole task budget, so a task leased three times
  could spend three budgets. Settling now works per gateway key
  (`gateway_keys.charged_usd`, `settles_at`; `tasks.usage_settles_at` is
  dropped), `CompleteTask` adds to the task's cost instead of replacing
  it, and a new lease's key gets what earlier leases left; with nothing
  left the task fails with `budget_exceeded`. The migration charges spend
  missed in the last day, which can raise finished runs' costs once.
- Gateway keys are revoked when their lease ends, not only at
  `CompleteTask` (ADR 0068). A task requeued after its lease expired, or
  cancelled with its run, kept a live key until its TTL, so a runner that
  had lost the lease could keep spending the budget. Every issued key is
  now recorded in `gateway_keys`, and the gateway upkeep loop (which also
  settles usage) revokes keys whose lease ended, retrying failures.
- A run the engine cannot process is held instead of failed or retried
  forever (ADR 0067). A run whose state could not be decoded was claimed
  again every second and starved the runs behind it (with one worker, a
  healthy run never started); one whose `Reconcile` errored or panicked
  was failed with `engine_error`, losing its approvals and agent work.
  Both now get `runs.held_reason`, audit `run.held` and event
  `dev.bloomery.run.held`, and no wakeup. New `RunService.ResumeRun` /
  `bloomery run resume` (org-admin) resumes a held run after an upgrade
  or a data repair; `run cancel` works on held runs; `Run.held_reason`
  and `held_at` in the API, a `held` chip in the UI. The chat notifier
  backs off on such a run's message instead of claiming it ahead of the
  others.
- Gateway costs are no longer undercounted (ADR 0066): LiteLLM records
  spend in batches, so the figure read when a task completed missed the
  last calls (a real DeepSeek run was recorded 23% under). Completion now
  records it as provisional and a settler reads it again once the
  gateway's `UsageDelay` has passed (LiteLLM `usageDelay`, default 2m),
  rolling the difference up with audit `task.usage_settled`. The LiteLLM
  plugin sums the key's spend logs, which survive the key's deletion; the
  gateway contract now requires a revoked key's usage to stay readable,
  and `GatewayInfo` gets `usage_delay_ms`.
- The runs list (UI and `ListRuns`) shows each run's cost and budget; it
  showed $0.00 while the run page had the real figure.
- Checks no longer leak into commits (ADR 0065): files a verify check adds
  or changes in the agent's work tree (`__pycache__`, coverage, build
  output) are put back before the commit.
- The docker sandbox resolves a relative `egressProxyBinary` before
  mounting it; podman and docker mount only absolute paths.
- Merge request and ticket comments name `bloomery verify`, the offline
  verifier, instead of a command that does not exist.
- A sandbox asked for a read-only mount it cannot enforce now refuses it
  (`sandbox.ErrNotSupported`) instead of mounting it writable: the
  `process` sandbox and the example `sandbox-echo` plugin did. The sandbox
  conformance suite checks this for every provider.
- A server whose engine cannot start now exits with the engine's error
  instead of serving requests that no engine acts on.
- The runner retries a call the server reset by restarting. connect-go
  reports a reset connection as `canceled`, so an artifact upload during
  a server restart failed its task.
- Approvers of a pack workflow come from that pack's `roleMapping` only;
  another pack mapping a role of the same name no longer counts.
- The `realagent` test of the claude-code harness passes
  `ANTHROPIC_API_KEY` through the harness: the CLI's own login and the
  caller's environment never reach the sandbox, so it could not pass.

## [0.1.0] — 2026-12-12

First release: milestones M0–M9 of `docs/en/IMPLEMENTATION_PLAN.md`.
Details and self-checks per milestone are in `docs/PROGRESS.md`.

### Since the milestones
- `install.sh`: install a release binary after checking it against
  `SHA256SUMS`; the quickstart starts from it. CONTRIBUTING, SECURITY, code
  of conduct, issue and pull request templates.
- Skill registry (ADR 0025): `bloomery skill push` stores Agent Skills
  bundles by digest; the server refuses bundles that look like they hold
  secrets and ranks each by risk (0 instructions, 1 scripts, 2 network or
  MCP). A bundle is usable once an owner other than its pusher and author
  approves it (`bloomery skill approve`), except tier 0 at project scope.
  Reviewers read the bundle's files in the Inbox, on the Skills page or
  with `bloomery skill show`. Owners may be `unit:<path>` or
  `project:<name>`; a Skill cannot shadow a name in `skills.required`.
- McpServer review (ADR 0027): a run uses an McpServer only once its
  current spec is approved by an owner other than its author
  (`bloomery mcp approve`, `bloomery mcp list`, or the Inbox).
- A task failed by an MCP pin mismatch is audited as `mcp.pin_mismatch` and
  emits `dev.bloomery.mcp.pin_mismatch`.
  `sharedWith`, `deprecated` and `sunset` on Skills. Policy fields
  `skills.required`, `skills.maxActive`, `skills.maxRiskTier`.
- Runs freeze skill digests in their snapshot; runners fetch only the
  bundles their leased JobSpec names, check them, install them through the
  harness and list them in the task attestation.
- MCP gateway on the runner: http MCP servers reached through a random
  per-task URL, credentials from `runner.yaml` kept outside the sandbox,
  `toolPins` (`bloomery mcp pin`) enforced, tool changes after review fail
  the task with `mcp_pin_mismatch`; call counts in the attestation.
- UI: a Skills page (catalog, risk, review state, approve) and skill
  reviews in the Inbox; light and dark themes; an API tokens page.
- Guide: [Skills and MCP servers](docs/en/guide/skills.md).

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
