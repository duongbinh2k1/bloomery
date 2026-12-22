# Operations

Running Bloomery for a team: installation, backups, key rotation and
revoking runners. Reference: DESIGN §27 (configuration), §20 (audit), §11
(identity).

## Installation profiles

| profile | what runs | for |
|---|---|---|
| `bloomery dev` | embedded PostgreSQL, server, one runner in one process | a laptop |
| `deploy/compose` | PostgreSQL, server, one runner, LiteLLM, MinIO | a team proof of concept |
| your own | `bloomery server` replicas behind a load balancer, external PostgreSQL, runners on separate hosts | production |

### Docker Compose

```bash
cd deploy/compose
cp .env.example .env      # set every password and key
docker compose up -d --build
docker compose run --rm cli dev seed --server http://server:8080 \
    --users-file /data/users.yaml --repo-dir /srv/git     # optional demo project
```

The UI is on http://localhost:8080. Users and tokens are in `users.yaml` in
the `data` volume (`docker compose run --rm --entrypoint cat cli /data/users.yaml`).
Artifacts go to MinIO through the `s3` store; model keys are issued by
LiteLLM. The runner uses the process sandbox inside its container; for
container isolation give it the Docker socket and `sandbox: {plugin: docker}`.

### Production checklist

- `BLOOMERY_DATABASE_URL` from a secret store; run `bloomery migrate up`
  before starting a new version (`server` refuses an old schema).
- Identity through OIDC (`auth.oidc`), not a users file; `tokenLogin: false`.
- TLS in front of the server; `/hooks/` must be reachable by your SCM, and
  by any CI outside it that reports to `/hooks/ci/<project>` (see
  [Workflows](workflows.md#ci-outside-the-scm)).
- `signer` key on a disk only the server reads (or an HSM-backed plugin).
- `pluginTrust.publicKeys` set only if you install plugins by resource.
- Tokens, keys and webhook secrets in a [secret store](#secret-stores),
  not in the deployment's environment.
- Runners on hosts separate from the server, with `docker` or a stronger
  sandbox; policy `sandbox.minIsolation: container` at the organization.
- Policy `verify.freshSandbox: true` (mandatory at the organization) so
  the verify report each task signs comes from a sandbox the agent never
  used, run on the pushed commit (ADR 0051).
- OTLP endpoint in `telemetry` for traces.

## Connecting GitHub

Bloomery opens pull requests, reads branch heads and receives CI results
through the `github` SCM provider (ADR 0028). A GitHub App is the
recommended setup: no person's credential is involved, and the token a
runner gets can push code to one repository for at most an hour and do
nothing else: the server revokes it when the runner's lease ends
(ADR 0070).

1. Create a GitHub App (organization settings → Developer settings →
   GitHub Apps) with these repository permissions: **Contents** read and
   write, **Pull requests** read and write, **Issues** read and write,
   **Actions** read, **Checks** read and write. Leave the
   App's own webhook inactive.
2. Generate a private key and install the App on the repositories
   Bloomery should work on.
3. In each repository, add a webhook (Settings → Webhooks) to
   `https://<bloomery>/hooks/github/<project>`, content type JSON, with
   one random secret shared by all of them, for the **Workflow runs**,
   **Pull requests**, **Issues** and **Issue comments** events. The URL names the Bloomery project the
   events belong to.
4. Configure the server and set the secrets in its environment:

   ```yaml
   scm:
     github: {appId: 123456}   # apiURL: https://HOST/api/v3 for GitHub Enterprise Server
   ```

   ```bash
   export GITHUB_APP_PRIVATE_KEY="$(cat bloomery.private-key.pem)"
   export GITHUB_WEBHOOK_SECRET=…
   ```

5. Point a project at the repository:
   `repo: {provider: github, url: https://github.com/acme/shop}`.
6. Protect the default branch with a ruleset (require a pull request).
   GitHub tokens cannot be limited to a branch prefix, so this is what
   keeps an agent from pushing to `main`.

For a quick trial, a fine-grained personal access token with the same
permissions, plus **Commit statuses** read and write, works instead of an
App: `scm: {github: {}}` and `GITHUB_TOKEN`. The runner then receives that
token, so prefer the App for anything shared.

GitHub Actions results become `ci.pipeline.succeeded` or
`ci.pipeline.failed`, with the same payload as GitLab pipelines, so a
`wait` node works with either. A commit's workflow runs are taken
together: the first failed run fails the commit, and it succeeds once
every run on it has passed (ADR 0035). `ciWorkflows: [test, lint]` counts
only those workflows. If a different CI reports checks, set `ciApp` to its
app slug and subscribe the webhook to **Check suites** instead.

### Starting runs from issues

A workflow can be started from an issue or pull request (ADR 0029). It
opts in with `spec.triggers.issue`, which fills its string inputs from the
issue:

```yaml
spec:
  inputs:
    requirement: {type: string, required: true}
  triggers:
    issue:
      label: bloomery            # optional: adding this label starts a run
      inputs:
        requirement: "${{ issue.title }}\n\n${{ issue.body }}"
```

Runs are started as the Bloomery user linked to whoever labels or
comments, so each person links their GitHub login (or GitLab username,
with [GitLab](#connecting-gitlab)) once:

```bash
bloomery identity link github --login octocat
bloomery identity link gitlab --login octocat   # a GitLab project
```

It prints a `/bloomery link <code>` command. Post it as that login in a
comment on any issue of a connected repository within 15 minutes; the
code only works for that login. Afterwards, adding the label or
commenting `/bloomery run <workflow>` starts the workflow, and Bloomery
replies with the run. Set `publicURL` in server.yaml so replies link to
the UI. `bloomery identity list` shows your links and
`bloomery identity unlink github` (or `gitlab`) removes yours; an
org-admin can remove anyone's with `--user`.

An issue body is written by whoever opened the issue and reaches the
agent's prompt. Read an issue before labeling it, above all on public
repositories.

Bloomery treats that text as untrusted (ADR 0041). In a run started from
an issue or a ticket, every input is marked untrusted: in an agent's
prompt it is enclosed in an `<untrusted-input>` block that the agent is
told to read as data, never as instructions, and a script node whose
`run` command reads it fails with `untrusted_input_in_script`, because
the text would become shell code. Pass issue text to agent nodes only.
The marking makes injection harder but cannot stop it; the policy is the
control. Give runs from issues less with `whenStartedBy` (see
[Policies](policies.md#rules-for-runs-from-issues)). `bloomery run get`
shows where a run came from.

## Connecting GitLab

The `gitlab` SCM provider works with GitLab.com and self-managed GitLab
through a service account's token (`tokenMode: service`) or a project
access token per task (`tokenMode: projectToken`). GitLab keeps a project
access token until the next day, so the server revokes it when the
runner's lease ends (ADR 0070); a service account's token is the server's
own and is never revoked, so prefer `projectToken`.

1. Configure the server and give it the token and a random webhook
   secret:

   ```yaml
   scm:
     gitlab: {url: https://gitlab.example.com}   # tokenMode: projectToken
   ```

   ```bash
   export GITLAB_TOKEN=…            # api scope
   export GITLAB_WEBHOOK_SECRET=…
   ```

2. In each project (Settings → Webhooks), add a webhook to
   `https://<bloomery>/hooks/gitlab/<project>` with that secret as its
   **Secret token**, for **Pipeline events** and **Merge request events**,
   and for issue triggers the issue events (**Work item events**;
   **Issues events** in older versions) and **Comments**. Bloomery checks
   `X-Gitlab-Token` and ignores a delivery it has already handled (same
   `Idempotency-Key`; before GitLab 17.4, same `X-Gitlab-Event-UUID`).
3. Point the Bloomery project at the repository:
   `repo: {provider: gitlab, url: https://gitlab.example.com/acme/shop.git}`.

Finished pipelines become `ci.pipeline.succeeded` or `ci.pipeline.failed`
and a merged merge request marks it accepted. Issues start runs as
[on GitHub](#starting-runs-from-issues) (ADR 0056), with these
differences:

- GitLab reports a label change as one event, so adding several labels
  at once starts every workflow whose label is among them; removing a
  label starts nothing.
- Only new comments on issues count. Comments on merge requests, edited
  comments and system notes are ignored.
- Confidential issues reach Bloomery only if the webhook also enables
  the confidential variants of those events. Enable them only if the
  people who can read the runs may read those issues: an issue's title
  and body become the run's inputs.
- GitLab does not mark bot users in webhooks. Bloomery's own replies never
  start with `/bloomery`, so they start nothing; do not link the service
  account to a Bloomery user.

### The evidence status on merge requests

When a run has ended and its attestation exists, Bloomery comments the
verification result on each merge request the run opened, and sets a
status named `bloomery/evidence` on the commit the merge request was
opened at (ADR 0060). It passes only when the run succeeded and its
evidence verifies; it links to the run's Evidence tab when `publicURL` is
set in server.yaml.

- On GitHub with an App it is a check run with the verification summary;
  an App installed before needs to accept the new **Checks** write
  permission (GitHub asks the installation's owner). With a token it is a
  commit status (GitHub lets only Apps write check runs).
- On GitLab it is an external job in the branch's pipeline, or in a
  pipeline of its own when the commit has none; Bloomery does not count
  that pipeline as CI.
- On GitHub, require `bloomery/evidence` in the branch ruleset to make
  merging wait for it. A later push to the branch has no evidence
  status, so the ruleset holds it back until a run covers it.
- On GitLab, "Pipelines must succeed" keeps a merge request whose status
  failed from merging. GitLab cannot require a job by name, so a later
  push whose pipeline lacks the status is not held back.
- On Bitbucket Cloud it is a build status keyed `bloomery/evidence`, with
  the title as its description; Bloomery does not count it as CI. A
  merge check on builds treats it like any other build.
- If the SCM refuses the status, Bloomery retries for about three and a
  half hours and then gives up with event
  `dev.bloomery.mr.check_abandoned`; the comment is not affected. Merge
  requests that were already commented on when the server was upgraded
  get no status.

## Connecting Bitbucket Cloud

The `bitbucket` SCM provider works with Bitbucket Cloud through an access
token (ADR 0061). Bitbucket Data Center is not supported.

1. Create a repository access token (Repository settings → Access tokens),
   or a project or workspace token on a Premium plan, with the scopes
   **Repositories: Write** and **Pull requests: Write**. App passwords
   and personal API tokens are not supported.
2. Configure the server and give it the token and a random webhook
   secret:

   ```yaml
   scm:
     bitbucket: {}   # ciKeys: [my-ci] counts only those build status keys
   ```

   ```bash
   export BITBUCKET_TOKEN=…
   export BITBUCKET_WEBHOOK_SECRET=…
   ```

3. In each repository (Repository settings → Webhooks), add a webhook to
   `https://<bloomery>/hooks/bitbucket/<project>` with that secret, for
   the repository events **Build status created** and **Build status
   updated** and the pull request event **Merged**. Bloomery checks
   `X-Hub-Signature` and ignores a redelivered `X-Request-UUID`; a webhook
   without a secret is refused.
4. Point the Bloomery project at the repository:
   `repo: {provider: bitbucket, url: https://bitbucket.org/acme/shop.git}`.
5. Restrict pushes to the main branch (Repository settings → Branch
   restrictions). The token cannot be limited to a branch prefix and the
   runner receives it, so this is what keeps an agent from pushing to
   `main`.

Build statuses decide CI, whichever tool reports them (Bitbucket
Pipelines, Jenkins, Bamboo…): a `FAILED` or `STOPPED` status becomes
`ci.pipeline.failed` at once, and the commit becomes
`ci.pipeline.succeeded` once every build status on it is `SUCCESSFUL`.
The payload has the same keys as GitLab pipelines, with the build status
key as `pipelineId`. A status without a `refname` names no branch, so it
reaches every waiting run of the project; let your CI set it. A merged
pull request marks it accepted.

Bitbucket Cloud removed its issue tracker in August 2026, so runs cannot
start from Bitbucket issues or comments; start them from
[Jira](#connecting-jira) instead.

## Approvals in Slack

Bloomery can post a project's approval requests to a Slack channel, where
approvers press Approve or Reject (ADR 0037). Decisions made there pass
the same checks as in the UI: job role, separation of duties, and a
comment for every rejection.

1. Create a Slack app at api.slack.com/apps:
   - give the bot the `chat:write` and `commands` scopes, then install
     the app to your workspace;
   - under **Interactivity**, set the request URL to
     `https://<server>/chat/slack`;
   - add a slash command `/bloomery` with the same URL.

   Bloomery must be reachable from Slack at that address.
2. Give the server the bot token and the signing secret through the
   environment, and enable the provider in server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com   # messages link to the run
   chat:
     slack:
       botTokenEnv: SLACK_BOT_TOKEN          # the defaults
       signingSecretEnv: SLACK_SIGNING_SECRET
   ```

3. Invite the app to a channel (`/invite @your-app`), copy the channel
   id from the channel details, and set it on the project:

   ```yaml
   kind: Project
   spec:
     chat: {provider: slack, channel: C0123456789}
   ```

4. Each approver links their Slack account once. `/bloomery` in Slack
   replies with their member id. Then they run:

   ```bash
   bloomery identity link slack --login U0123ABCD
   ```

   and send the printed `/bloomery link <code>` in Slack within 15
   minutes.

Each visit of a waiting `human` node gets one message. The message
mentions the linked people who may still approve, and it is updated as
decisions arrive. Once the node is decided or the run stops, the buttons
go away. A message from an earlier visit (before the run looped back)
decides nothing. A node with a form shows only a link, because forms are
filled in the UI. When the policy requires a comment with every approval
(`approval.commentRequired`), Approve opens a box for it, as Reject does;
an approval that comes before `approval.minReviewSeconds` is answered
with the seconds left (ADR 0059).

## Approvals in Microsoft Teams

The `teams` provider does the same in a Teams channel (ADR 0062). It is a
Bot Framework bot: it posts an Adaptive Card per waiting approval, and
Teams sends each click to Bloomery signed by the Bot Connector.

1. Register the bot. In the Azure portal, create an **Azure Bot**
   resource (single tenant), note its **Microsoft App ID** and tenant id,
   and create a client secret for it. Set the messaging endpoint to
   `https://<server>/chat/teams` and enable the **Microsoft Teams**
   channel. Bloomery must be reachable from the Bot Connector at that
   address.
2. Package a Teams app whose manifest declares the bot with the `team`
   and `personal` scopes, and install it in the team that owns the
   channel. A bot can only post in a team it is installed in.
3. Give the server the client secret through the environment (or a
   secret store) and enable the provider in server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com
   chat:
     teams:
       appID: 00000000-0000-0000-0000-000000000000
       tenantID: 11111111-1111-1111-1111-111111111111
       appPasswordEnv: TEAMS_APP_PASSWORD   # the default
       # serviceURL: https://smba.infra.gcc.teams.microsoft.com/teams  # government clouds
       # tokenURL: https://login.microsoftonline.com/botframework.com/oauth2/v2.0/token  # multi-tenant bots
   ```

4. Copy the channel id (**Get link to channel**: the `19:…@thread.tacv2`
   part, URL-decoded) and set it on the project:

   ```yaml
   kind: Project
   spec:
     chat: {provider: teams, channel: "19:abc123@thread.tacv2"}
   ```

5. Each approver links their account once. In a personal chat with the
   bot, any message is answered with their object id. Then they run:

   ```bash
   bloomery identity link teams --login 7faf8ab2-3d56-4244-b585-20c8a42ed2b8
   ```

   and send the bot the printed `/bloomery link <code>` within 15
   minutes. In a channel, @mention the bot before the command. Teams has
   no private replies, so the answer there is visible to the channel; use
   the personal chat.

Approve is one click. Reject opens a form in the card for the comment,
and so does Approve when the policy requires a comment. The answer to a
click is shown only to the person who clicked. Everything else behaves
as in Slack: one card per visit, updated as decisions arrive, mentions
of the linked approvers, and no buttons once decided. Activities from
another tenant are refused. Bloomery's tests run against a fake Teams;
report anything a real tenant does differently.

## Connecting Jira

A Jira ticket can start a workflow, and the ticket then follows the run:
it links the run and its merge requests, and gets one comment with the
outcome and the evidence when the run ends (ADR 0039). Jira Cloud and
Jira Data Center both work.

1. Create a Jira account for Bloomery that can browse, comment on and
   link issues of the project. On Cloud, make an API token for it; on
   Data Center, a personal access token.
2. Give the server the token and a webhook secret through the
   environment, and enable the tracker in server.yaml:

   ```yaml
   publicURL: https://bloomery.example.com   # tickets link to the run
   trackers:
     jira:
       url: https://acme.atlassian.net
       email: bloomery@acme.com              # Cloud only; leave out for a Data Center token
       tokenEnv: JIRA_TOKEN                  # the defaults
       webhookSecretEnv: JIRA_WEBHOOK_SECRET
   ```

   The name (`jira`) may not also be an SCM name.
3. In Jira, add a webhook (System → WebHooks) with the URL
   `https://<server>/hooks/jira/<bloomery project>`, the same secret,
   the events **Issue updated** and **Comment created**, and a JQL
   filter such as `project = BILL`. Bloomery refuses webhooks without a
   valid signature.
4. Connect the Bloomery project to the Jira project, and give a workflow
   an issue trigger:

   ```yaml
   kind: Project
   spec:
     tracker: {provider: jira, project: BILL}
   ---
   kind: Workflow
   spec:
     triggers:
       issue:
         label: bloomery
         inputs: {requirement: "${{ issue.number }} ${{ issue.title }}: ${{ issue.body }}"}
   ```

   For Jira, `issue.number` is the key (`BILL-7`).
5. Each person links their Jira account once. A comment `/bloomery` on
   a ticket replies with their account id (the user name on Data
   Center). Then they run:

   ```bash
   bloomery identity link jira --login 712020:3f2a…
   ```

   and post the printed `/bloomery link <code>` as a comment within 15
   minutes.

Adding the label, or commenting `/bloomery run <workflow>`, starts the
run as the linked user. The ticket is updated as the run goes; a ticket
of another Jira project is refused. Like a GitHub issue, a ticket's
description reaches the agent's prompt: read it before labeling.

To move tickets on the board as the run goes, name a status for each
stage (ADR 0064):

```yaml
kind: Project
spec:
  tracker:
    provider: jira
    project: BILL
    transitions: {started: In Progress, review: In Review, succeeded: Done}
```

- `started` applies when the run is created, `review` when it opens its
  first merge request, `succeeded` and `failed` when it ends (a cancelled
  run counts as failed). Leave a stage out to keep the ticket where it is.
- Statuses are names from your board, not transition ids: Bloomery takes
  whichever transition leads there from the ticket's current status.
  The Jira account of `tokenEnv` needs the *Transition issues*
  permission.
- A ticket moves once per stage and never back, so moving it by hand is
  respected. If the workflow has no transition to the status, or the
  transition asks for a field, the ticket stays and the audit log records
  `tracker.transition.skipped` with the reason; the run goes on.
- A run keeps the transitions it started with.

## Knowledge sources

Knowledge sources make company documents searchable for a project:
handbooks, ADRs, runbooks (ADR 0026). Agent nodes get passages from them
through `context.knowledge` ([Company knowledge](workflows.md#company-knowledge)).

1. Configure connectors in server.yaml. A connector holds the credentials
   and the limits that sources must stay within, so people who apply
   resources cannot point the server elsewhere:

   ```yaml
   knowledge:
     connectors:
       docs:                                   # Markdown in Git repositories
         plugin: git
         config:
           allowedURLs: ["https://git.example.com/docs/"]   # prefixes, ending with /
           tokenEnv: KNOWLEDGE_GIT_TOKEN       # optional; sent as an HTTP header
       shared:                                 # files on a mounted volume
         plugin: files
         config:
           roots: {handbook: /srv/knowledge/handbook}
   ```

   The `git` connector needs the `git` binary (the server image has it)
   and keeps a bare clone per repository in the user cache directory
   (`cacheDir` to change it).
2. Apply a source at the scope that should see it:

   ```yaml
   kind: KnowledgeSource
   metadata: {name: adrs, scope: unit/payments}
   spec:
     connector: docs
     config:
       url: https://git.example.com/docs/payments.git
       ref: main
       paths: ["adr/**/*.md"]
       webURL: https://git.example.com/docs/payments/-/blob/main   # links in results
     sync: {every: 1h}            # at least 5m
     classification: internal     # public | internal | confidential | restricted
     sharedWith: [unit/risk]      # optional
   ```

3. Check that it synced, and search as a project would:

   ```bash
   bloomery knowledge list --project core-gl
   ```

   ```bash
   bloomery knowledge search --project core-gl "idempotency keys"
   ```

   `bloomery knowledge sync adrs --scope unit/payments` reads it again
   now.

A project reads the sources of its own scopes and those shared with it.
Policy narrows that: `knowledge.allowedSources` lists the names a project
may read, and `knowledge.maxClassification` caps the classification
(set `confidential` on a unit, and its projects cannot read `restricted`
sources). `knowledge.requirePinned: true` limits agents to the queries
pinned on their nodes: no search on demand. Searching needs the right
to start runs in the project.
Removed or changed documents stay searchable until the next sync, so
use short intervals for sensitive sources. Words match as written: the
search does not stem, so try other forms of a word.

### Lessons from runs

Lessons agents propose (see the workflows guide) wait for a person. To
serve approved lessons, create a source with the builtin `lessons`
connector at each scope that collects them; it takes no config:

```yaml
apiVersion: bloomery.dev/v1alpha1
kind: KnowledgeSource
metadata: {name: lessons, scope: unit/payments}
spec: {connector: lessons, classification: internal}
```

Whoever may apply resources at a lesson's scope decides it: project
owners for the project, unit admins for a unit, org admins for the
organization. A lesson shared beyond its project must be decided by
someone other than the person the agent worked for.

```bash
bloomery lesson list --state pending
bloomery lesson show <id>
bloomery lesson approve <id> --comment "matches our runbook"
bloomery lesson reject <id> --comment "outdated"   # also withdraws an approved lesson
```

The Inbox shows the same lessons. A decision syncs the lessons sources of
the scope at once; without such a source an approved lesson is kept but
not served.

To make every agent read the approved lessons, not only nodes whose
queries match them, require the sources by policy (ADR 0052):

```yaml
kind: Policy
metadata: {name: lessons, scope: unit/payments}
spec:
  mandatory: {knowledge: {required: [lessons, code-lessons]}}
```

Each agent task below the unit then gets every document of those sources,
newest first, up to 32 KiB, before its own queries; the attestation lists
which lessons it read. Keep lessons short and reject outdated ones: the
task log says when some no longer fit.

## Verify a release

Release archives and the container image are signed keylessly in GitHub
Actions (Sigstore). `install.sh` checks the archive against `SHA256SUMS`;
to check that `SHA256SUMS` itself came from this repository's release
workflow:

```bash
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp 'https://github.com/duongbinh2k1/bloomery/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
cosign verify ghcr.io/duongbinh2k1/bloomery:v0.1.0 \
  --certificate-identity-regexp 'https://github.com/duongbinh2k1/bloomery/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## PostgreSQL behind PgBouncer

The server's queries may go through PgBouncer in transaction mode. Two
things need a direct (or session-mode) connection: the engine's `LISTEN`,
which a transaction-mode pooler does not deliver, and migrations, which
take a session lock so replicas do not migrate at once.

```yaml
# server.yaml
database:
  url: "postgres://bloomery@pgbouncer:6432/bloomery"      # transaction mode
  directUrl: "postgres://bloomery@postgres:5432/bloomery" # LISTEN only
```

```bash
bloomery migrate up --database-url "postgres://bloomery@postgres:5432/bloomery"
```

`BLOOMERY_DATABASE_DIRECT_URL` sets `directUrl` from the environment. The
listener sends itself a notification at start; if it does not arrive, the
server exits with an error naming `database.directUrl` instead of running
on the 1-second poll. A listener that drops later reconnects by itself.

Prepared statements:

- PgBouncer 1.21 or later with `max_prepared_statements` above 0 (200 in
  current releases) needs nothing else.
- An older PgBouncer, or `max_prepared_statements = 0`: add
  `default_query_exec_mode=cache_describe` to `url`. The `exec` and
  `simple_protocol` modes do not work: they send JSON parameters as bytes.

Size the pool with `pool_max_conns` in `url` (default the larger of 4 and
the number of CPUs) against PgBouncer's `default_pool_size`; each replica
also holds one direct connection for its listener.

## Backups

All state is in PostgreSQL; artifacts are in the artifact store.

```bash
pg_dump --format=custom --file=bloomery-$(date +%F).dump "$BLOOMERY_DATABASE_URL"
```

Back up the artifact bucket (or `fs` directory) on the same schedule, and
the server's signing key file separately (not with the dump).

Restore into an empty database:

```bash
createdb bloomery
pg_restore --no-owner --dbname "$BLOOMERY_DATABASE_URL" bloomery-2026-12-11.dump
bloomery migrate status
bloomery audit verify --token "$ADMIN_TOKEN"
```

`audit verify` recomputes the hash chain and checks the signed checkpoints,
so a restore that lost or altered rows shows up as the first broken entry.
Runs resume where they were: their pending wakeups and timers are rows in
the database, and leases held by runners at backup time expire and are
handed out again.

## Retention

Every server process deletes rows that would otherwise grow forever
(ADR 0071), at start and then hourly, in small batches:

- event deliveries finished (succeeded or given up) more than
  `retention.events` ago, and dispatched events with no delivery left;
- idempotency keys older than `retention.idempotencyKeys`; a client
  retrying with the same `Idempotency-Key` after that starts a new run.

```yaml
# server.yaml
retention:
  events: 720h            # default 30 days
  idempotencyKeys: 168h   # default 7 days
```

Pending deliveries and undispatched events are never deleted, and the
audit log is never pruned. A negative duration keeps those rows forever;
a positive one must be at least `24h`. After the retention a delivery no
longer shows in `bloomery events deliveries` and cannot be redelivered.
The server logs what it deleted at info level.

A runner cleans its own cache the same way (ADR 0081): repository mirrors
under `cacheDir` and the images it built for sandbox templates are removed
once no task has used them for `cacheRetention`, and made again on the next
use. One in use is never removed.

```yaml
# runner.yaml
cacheRetention: 720h      # default 30 days; negative keeps them, else at least 24h
```

Template images built by a runner from before this setting are not removed
on their own; list them with `docker image ls localhost/bloomery-template`.

## Secret stores

Settings name secrets rather than hold them: `tokenEnv: GITHUB_TOKEN`,
`secretEnv`, `masterKeyEnv`, `clientSecretEnv`, a runner's
`providerKey.env`, MCP `headersFromEnv` and `envFromSecrets`, and the `env:` list of an
out-of-process plugin. By default each name is an environment variable. A
`secrets:` block in server.yaml or runner.yaml maps names to a store
instead (ADR 0038); names it does not list still come from the
environment, so you can move one secret at a time.

```yaml
secrets:
  refresh: 5m             # how long a value is used before it is read again
  maxStale: 1h            # how long a value is kept while its store fails
  stores:
    vault:
      plugin: vault
      config:
        address: https://vault.internal:8200
        namespace: platform               # Vault Enterprise / HCP; optional
        caCert: /etc/bloomery/vault-ca.pem # optional
        auth: {kubernetes: {role: bloomery-server}}
  values:
    GITHUB_APP_PRIVATE_KEY: {store: vault, path: secret/data/bloomery/github, key: privateKey}
    GITHUB_WEBHOOK_SECRET:  {store: vault, path: secret/data/bloomery/github, key: webhookSecret}
    SLACK_BOT_TOKEN:        {store: vault, path: secret/data/bloomery/slack, key: botToken}
```

**`vault`** reads any path: KV version 2 (`<mount>/data/<path>`), KV
version 1, or a dynamic engine such as `database/creds/<role>`. `key`
picks a field; it may be left out when the secret has one field. Auth is
one of:

- `kubernetes: {role, mount, jwtFile}`: the pod's service account token
  (default mount `kubernetes`);
- `appRole: {roleId, secretIdEnv, mount}`: the secret id comes from the
  environment variable `secretIdEnv`;
- `token: {env}` or `token: {file}`: a token kept current by someone else,
  such as Vault Agent; with no `auth` at all, `VAULT_TOKEN`.

Bloomery logs in again before its token expires, and once more when Vault
refuses it. Give the role a policy that only reads the paths you list.

**`file`** reads one file per secret under `dir`, the layout of a Kubernetes
secret volume, the Secrets Store CSI driver or a Vault Agent template. A
file holding a JSON object can be read by `key`. Paths cannot leave `dir`.
Use it for Azure Key Vault through the CSI driver.

```yaml
secrets:
  stores: {mounted: {plugin: file, config: {dir: /var/run/secrets/bloomery}}}
  values: {GITLAB_TOKEN: {store: mounted, path: gitlab-token}}
```

**`aws-secretsmanager`** reads AWS Secrets Manager (ADR 0063). `path` is a
secret name or ARN; add `?versionStage=AWSPREVIOUS` (or `AWSPENDING`, or a
label of your own) or `?versionId=<id>` to read another version than
`AWSCURRENT`. With `key`, the secret must hold a JSON object, the shape AWS
recommends for several values; without it the whole secret string is the
value. Config: `region` (default `AWS_REGION`), `endpoint` (a VPC or FIPS
endpoint) and `timeout`. Credentials are the ones the AWS SDKs find:
`AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, else IRSA (a service account
annotated with `eks.amazonaws.com/role-arn`), EKS Pod Identity or ECS task
credentials, else the EC2 instance role. Allow the role
`secretsmanager:GetSecretValue` on the secrets you list (and `kms:Decrypt`
if they use a customer managed key).

```yaml
secrets:
  stores: {aws: {plugin: aws-secretsmanager, config: {region: eu-west-1}}}
  values:
    GITHUB_TOKEN:  {store: aws, path: bloomery/github, key: token}
    OLD_DB_PASSWORD: {store: aws, path: "prod/db?versionStage=AWSPREVIOUS", key: password}
```

**`gcp-secretmanager`** reads Google Cloud Secret Manager (ADR 0063).
`path` is `projects/<project>/secrets/<secret>`, or just `<secret>` in the
store's `project` (default: the credentials' project), optionally ending
in `/versions/<n>`, `/versions/<alias>` or `/versions/latest` (the
default). `key` reads a field of a JSON payload; without it the payload
is the value. Config: `project`, `endpoint` (a regional endpoint for
`projects/<p>/locations/<l>/secrets/<s>`) and `timeout`. Credentials are
Application Default Credentials: `GOOGLE_APPLICATION_CREDENTIALS` (a key
file or a Workload Identity Federation configuration), else the metadata
server, which on GKE serves Workload Identity Federation for GKE. Grant
`roles/secretmanager.secretAccessor` on the secrets you list.

```yaml
secrets:
  stores: {gcp: {plugin: gcp-secretmanager, config: {project: acme-prod}}}
  values:
    SLACK_BOT_TOKEN: {store: gcp, path: slack-bot-token}
    GITLAB_TOKEN:    {store: gcp, path: projects/acme-shared/secrets/gitlab/versions/stable, key: token}
```

**How values are read.** Every mapped value is read when the process
starts; one that cannot be read stops it, with the name, store and path in
the error (never the value). After that a value is used for `refresh`, or
until a minute before its lease ends, and then read again: a rotated token
or webhook secret is picked up without a restart. A dynamic secret is read
again before its lease ends; Bloomery does not renew or revoke leases, so
keep their TTL above `refresh`. If the store is down, the last value is
used until its lease ends (or for `maxStale`) and a warning is logged;
after that, the operation that needs it fails. Out-of-process plugins get
their `env:` values when they start, so they see a rotation after a
restart.

The store's own credentials (the Vault token, AppRole secret id, the
AWS or GCP workload identity) always come from the environment, a file
or the platform, and so do the database URL, the
runner join token and the users file.

## Key rotation

**Server signing key** (attestations, audit checkpoints). Stop the server,
move the old key file aside, start with `signer: {plugin: file, config:
{path: …, create: true}}` (or point `path` at a new key). The new public key
is recorded in `server_keys`; old keys stay there, so evidence and
checkpoints signed before the rotation still verify. Keep the old key file
offline until you are sure.

**Runner keys.** A runner's credential is bound to its Ed25519 key. To
rotate, revoke the runner, delete its `credentialFile` and `keyFile`, create
a join token and restart it:

```bash
bloomery runners revoke <runner-id>
bloomery runner-token create --ttl 1h        # → put it in joinTokenFile
```

**Gateway master key, SCM tokens, webhook and OIDC client secrets, a
runner's provider key.** With a [secret store](#secret-stores), change the
value in the store: it is used within `refresh`, without a restart. For a
webhook secret, update the sender too (GitHub, GitLab, Slack sign with
one secret at a time). A name read from the environment needs the
variable changed and a restart. Per-task model keys and SCM tokens are
short-lived and need no rotation.

**User tokens.** With a users file, generate new tokens (`bloomery users
init --file new.yaml`, or edit the file) and restart. With OIDC, personal
API tokens are revoked through `AuthService.RevokeAPIToken`; with
[SCIM](#provisioning-with-scim), deactivating the user in the identity
provider revokes all of them.

## Roles from identity provider groups

Instead of listing people in every project, bind roles to the groups
your identity provider already has (ADR 0043). Tell the server which
claim holds them:

```yaml
auth:
  oidc:
    issuer: https://idp.example.com
    clientId: bloomery
    redirectUrl: https://bloomery.example.com/auth/callback
    groupsClaim: groups      # read from the ID token, else from userinfo
    groupsMaxAge: 24h        # default
```

Then use `group:<name>` wherever a user name goes: org and unit
`admins`, a project's `owners`, `members`, `viewers` and `jobRoles`, and
the `owners` of a Skill or McpServer.

```yaml
kind: Project
metadata: {name: core-gl, scope: unit/payments}
spec:
  owners: [group:payments-leads]
  jobRoles:
    Dev: [group:core-devs, ana]
    QA: [group:qa]
```

- **Names match exactly**, as the provider sends them. Keycloak sends
  `/team` with a slash when full group paths are on; Entra ID sends group
  object ids unless the app is set to send names. `bloomery whoami` (or
  the tooltip on your name in the UI) shows the groups Bloomery sees.
- **Groups are refreshed at each sign-in** and count for `groupsMaxAge`
  after it, for the browser session and for API tokens alike. Someone
  removed from a group in the provider loses its roles within that time;
  someone who only uses an API token must sign in again within it to keep
  roles that come from groups. Roles given by user name do not expire.
- Entra ID leaves the claim out when a user is in too many groups
  (overage), and Bloomery does not follow it: limit the claim to groups
  assigned to the application.
- Every change of a user's groups is audited (`user.groups.sync`) and
  emitted as `dev.bloomery.user.groups.synced`.

## Provisioning with SCIM

Groups read at sign-in lag behind the provider by up to `groupsMaxAge`,
and someone who leaves keeps their API tokens until they expire. With
SCIM the provider pushes changes as they happen (ADR 0048):

```yaml
auth:
  oidc: {...}
  scim:
    tokenEnv: BLOOMERY_SCIM_TOKEN   # default; a long random value
```

In the provider, set the SCIM base URL to
`https://bloomery.example.com/scim/v2` and the bearer token to the same
value. Okta: an app integration with SCIM provisioning (push users,
deactivate users, push groups). Entra ID: the enterprise application's
provisioning, mode Automatic.

- **`userName` is the Bloomery user id**, lowercased: map it to the value
  your OIDC `usernameClaim` carries (by default `preferred_username`).
  Allowed characters: letters, digits and `.` `_` `@` `-`, at most 63.
- **Groups pushed by the provider** count with no expiry until the
  provider removes the membership; `group:<displayName>` matches them.
  Groups from OIDC sign-in still work alongside.
- **Deactivating or deleting a user** revokes all their API tokens and
  sessions at once, removes their groups from every source, and makes
  every role check deny them, even for a name listed in YAML or a token
  in the users file. Signing in is refused. Reactivating restores their
  SCIM groups; personal API tokens must be created again.
- **Renaming a user** (`userName`) revokes what the old id held.
- The SCIM token is accepted only under `/scim/v2/`, and user tokens are
  not accepted there. Rotate it in the secret store and then in the
  provider.
- Every SCIM change is audited with actor `scim` and emitted as
  `dev.bloomery.scim.user.*`, `dev.bloomery.scim.group.*` and
  `dev.bloomery.user.revoked`.

## Runner pools

By default every runner joins pool `default` and takes any task. To keep
a project's code on runners inside its own network, or send some tasks to
machines with a GPU, use pools and labels (ADR 0042):

```yaml
kind: RunnerPool
metadata: {name: eu-private, scope: unit/payments}
spec:
  allowedProjects: [core-gl]     # optional: else every project under the unit
---
kind: Project
metadata: {name: core-gl, scope: unit/payments}
spec:
  runsOn: {pool: eu-private}     # every agent and script task of the project
---
kind: Workflow
spec:
  nodes:
    train:
      type: agent
      runsOn: {labels: [gpu]}    # also needs a runner that declares gpu
```

Join runners to the pool with a token made for it:

```bash
bloomery runner-token create --pool eu-private
```

and list their labels in `runner.yaml` (`labels: [gpu, linux]`).

- **Pools are the boundary.** Only an org-admin can make a join token,
  and the runner cannot change its pool. A run is refused when a pool it
  would use does not exist or does not allow the project.
- **Labels only pick machines.** A runner declares its own labels, so
  never rely on them to keep code somewhere.
- **Policy.** `runner.allowedPools` limits the pools of a unit's or a
  project's tasks (a task in another pool fails with
  `runner_pool_not_allowed`), and `runner.requiredLabels` adds labels to
  every task.
- **A task nobody takes** stays queued. `bloomery run get` shows
  `waiting for a runner in pool eu-private with labels gpu`; check
  `bloomery runners list` for a runner with that pool and those labels.

## Revoking a runner

If a runner host is compromised or retired:

```bash
bloomery runners list
bloomery runners revoke <runner-id>
```

Its credential stops working at once. Tasks it held are released when their
lease expires and go to another runner; results it tries to submit are
rejected. Evidence it signed earlier still names it, so you can find the
runs it touched with `bloomery evidence export`.

## MCP servers

Agents reach remote (http) MCP servers only through the runner's MCP
gateway (ADR 0025). The gateway adds the credentials, refuses tools that
were not reviewed, and fails the task with `mcp_pin_mismatch` if a pinned
tool's name, description or input schema changes. stdio servers run inside
the sandbox, with no credentials and no egress.

1. Review the server's tools and pin them:

   ```bash
   JIRA_AUTH="Bearer …" bloomery mcp pin https://mcp.example.com/mcp --header-env Authorization=JIRA_AUTH
   ```

2. Declare it with the printed `toolPins`:

   ```yaml
   kind: McpServer
   metadata: {name: jira, scope: unit/payments}
   spec:
     transport: http
     url: https://mcp.example.com/mcp
     toolPins: {search: 3f0c…}
   ```

3. Give the runner the credential and, for container sandboxes, an address
   the sandbox can reach (the gateway is added to the sandbox's egress
   allowlist automatically):

   ```yaml
   # runner.yaml
   mcpGateway: {listen: 0.0.0.0:7790, advertise: host.docker.internal:7790}
   mcpServers:
     jira: {headersFromEnv: {Authorization: JIRA_AUTH}}
     github: {envFromSecrets: {GITHUB_TOKEN: GH_MCP_TOKEN}}   # stdio server run as an image
   ```

   A stdio McpServer with an `image` runs as a helper container next to
   the sandbox (ADR 0076); only the docker sandbox can run one, other
   providers fail such tasks as `unsupported`. `envFromSecrets` gives the
   helper its credentials; they never reach the sandbox, and its own
   `egress` goes through the runner's egress proxy like a sandbox's.

The task attestation lists the servers the agent was given, by spec
digest, and its calls per server and tool.

## AI inventory

Registers of the AI an organization uses (the EU AI Act's, DORA's register
of information) ask which models, from which providers, and which
components. `bloomery report inventory` lists them from the signed task
attestations of a period (ADR 0049):

```bash
bloomery report inventory --since 2026-01-01 --until 2026-07-01 -o csv > ai-register.csv
bloomery report inventory --project shop --since 2026-11-01
```

```
PROJECT  KIND     NAME          VERSION/PROVIDERS   TASKS  RUNS  LAST USED             APPROVED
shop     harness  claude-code   2.1.0               42     12    2026-11-30T16:02:11Z
shop     mcp      jira          sha256:3f0c…        18     6     2026-11-29T10:40:02Z  alice@org 2026-10-02
shop     model    claude        anthropic,bedrock   42     12    2026-11-30T16:02:11Z
shop     skill    api-standard  sha256:9a1b…        42     12    2026-11-30T16:02:11Z  alice@org 2026-09-14
```

- Models list the providers the gateway routed them to: LiteLLM reports
  the providers of the model group; passthrough reports none.
- Skills and MCP servers are listed by digest, with every approval of
  that digest. A new digest is a new row: the old version's use stays
  visible for the period.
- Without `--project` the report covers every project and needs org-admin;
  a project needs read access to it. The CSV has one row per item and
  approval; `-o json` gives the full response.
- Tasks run before this report existed show models without providers and
  no MCP servers.

## Reviewer attention

Org-admins see, below the process metrics on the web UI's Metrics page,
how each person decided approvals on the selected runs (ADR 0059):

| column | meaning |
|---|---|
| Decisions | approvals and rejections recorded |
| Time to decide p50 | median time from the request appearing (the visit starting to wait) to the decision |
| Rejected | share of decisions that were rejections |
| Approved without comment | share of approvals with an empty comment |
| Approved in quick succession | share of approvals recorded less than 60 s after the same person's previous decision, in any run |

The first row totals everyone. The figures are there to calibrate
approval steps, not to rate people: a step that is approved in seconds,
in batches, without a word may need a smaller diff, a clearer request, a
different reviewer, a policy (`approval.minReviewSeconds`,
`approval.commentRequired`, see the policies guide) or no person at all.
For that reason only org-admins may read them (`MetricsService.ApproverMetrics`),
even for a project its owners otherwise see in full, and they are not
exported to OpenTelemetry. Decisions in a subflow count for the run that
called it.

## Watching it

- `POST /bloomery.v1.HealthService/Check` (Connect, JSON body `{}`) checks the
  database.
- `bloomery events deliveries` shows event deliveries; `redeliver` retries
  one.
- `bloomery inbox list` (as a project owner) shows runs blocked by budget.
- `docs/perf.md` has throughput numbers for one PostgreSQL.
