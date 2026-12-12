# Roadmap

Where Bloomery is going next. This is a plan, not a promise: priorities
move with what early users need. The full list of deferred work, with
the reasons behind each item, is in [BACKLOG.md](BACKLOG.md); finished
work is in the [changelog](../CHANGELOG.md).

## v0.1 (released)

The governed workflow engine: layered policy, sandboxed agents on your own
runners, signed evidence, human approvals, budgets, GitLab, a web UI and
the plugin system.

## v0.2 (in progress)

Theme: run the agents your teams already use, on the platforms they
already work in, with the company's knowledge, and keep every step
governed.

### Done so far

- GitHub as an SCM, with a GitHub App and CI results from GitHub Actions.
- Runs started from issue labels and comments, from schedules, and from
  Jira tickets that then follow the run, moving across the board as it
  goes.
- Runs record where they came from; policy can give runs from issues less,
  and issue text reaches agents marked as untrusted, never shell commands.
- Runner pools: tasks stay on runners in a project's network zone or with
  the right hardware, enforced by policy.
- Roles from identity provider groups: `group:<name>` in admins, owners,
  members and job roles, refreshed at each OIDC sign-in.
- The declarative `cli` harness, to run any agent CLI with a headless
  mode.
- Workflows shipped in packs, and a starter pack (`fix-issue`).
- Approvals from Slack and Microsoft Teams.
- Secret stores: HashiCorp Vault, AWS Secrets Manager, GCP Secret Manager
  and mounted secret files.
- A secret scan of everything an agent pushes.
- Knowledge sources: Markdown from Git repositories and directories,
  searched with each project's permissions and policy, given to agent
  nodes as pinned passages or searched on demand through the runner's
  MCP gateway, and listed in the signed evidence.
- Lessons from runs: agents propose them, a person approves them in the
  Inbox or the CLI, and only then do other agents find them; policy can
  give every agent the approved lessons of its scope.
- Protected check files set by policy for every project: a change to a
  lint config or architecture test fails the task, or waits for a named
  role to approve it.
- Subflows: a workflow step that runs another workflow, for shared steps
  such as a security review and for chains from an epic to features.
- Checks on the integrated branch: stories built in parallel are merged
  and checked together before the run branch is pushed.
- Routing by the files a change touches: the runner signs the list of
  changed files, and a gate can send a change under a path to a review.
- Agents that resolve merge conflicts between parallel stories, checked
  before anything is pushed.
- SCIM provisioning: the identity provider pushes users and groups, and
  deactivating someone ends their sessions, tokens and roles at once.
- The spec or design an approver signs off, rendered in the Inbox item next
  to the decision.
- An AI inventory report: harnesses, models with their providers, Skills
  and MCP servers in use per project and period, with who approved them,
  from the signed evidence.
- PostgreSQL behind PgBouncer in transaction mode, with a direct
  connection for the engine's listener and migrations.
- Check rules shipped in a pack: lint configuration and architecture
  rules mounted read-only for every agent's checks, so parallel agents
  are held to the same rules and cannot loosen them.
- Checks run again on the task's commit in a sandbox the agent never
  used, before it is pushed, when policy asks for it.
- A reference pack for one feature built by several agents in parallel:
  a shared foundation first, a required reuse-first skill, duplication
  and size checks no agent can loosen, a consolidation step and a weekly
  architecture health review.
- Secrets already committed to the repository are found before an agent
  reads them: a warning by default, or the task stops when policy says so.
- Holdout checks a QA team owns, run on each agent's commit in a sandbox
  the agent never used; agents never see the tests or their output.
- The repository's AGENTS.md reaches Claude Code agents on every CLI
  version, without a CLAUDE.md in the repository.
- CI results from Jenkins, Buildkite and other CI outside the SCM, through
  a signed per-project webhook instead of a Bloomery token.
- The evidence next to the merge button: a `bloomery/evidence` check run
  or commit status on each merge request, linking to the run's evidence.
- Approvals that get looked at: policy can require a comment and a
  minimum time before approving, and org-admins see how approval steps
  are decided, to calibrate them.
- Bitbucket Cloud as an SCM, with CI results from any tool that reports
  build statuses.

### Planned

- **More agents.** First-class Codex and OpenCode harnesses, and the `cli`
  profiles checked against the real CLIs.
- **Skill and MCP registry, the rest.** Skills from OCI and Git sources,
  and stdio MCP servers run from pinned images.
- **Starter packs that pay off on day one.** Fix a bug from an issue,
  upgrade dependencies, fix a scanner finding, raise test coverage, each
  run against real repositories with a real agent and its cost recorded.

### Next candidates

Picked by demand from pilots; any of these may move into v0.2:

- Kubernetes sandbox (one Pod per task) and a Helm chart.
- Monthly budgets per unit and project, and a cost report for chargeback.
- Retention, legal hold, and audit export to a SIEM.
- Azure DevOps.
- Microsoft Teams approvals; AWS and GCP secret managers.

## Later

Air-gapped installation, compliance reports mapped to ISO 27001 and
SOC 2, a plugin and pack catalog, plugin SDKs for TypeScript and Python,
A2A, a Backstage plugin, and an editor entry point. See
[BACKLOG.md](BACKLOG.md).

## Influencing the roadmap

Open a feature request describing the problem you are trying to solve, or
start a thread in Discussions. Items with a concrete pilot behind them
move first.
