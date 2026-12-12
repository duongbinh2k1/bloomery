# 0039 — Issue trackers (Jira)

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0029 starts runs from GitHub issues: a label or a `/bloomery run`
comment, by the person linked to that login. In most enterprises the work
is tracked in Jira, not in the repository's issues, and people expect the
ticket to show what happened: which run, which merge request, whether it
succeeded and where the evidence is.

Jira is not an SCM. A project's repository lives in GitHub or GitLab
while its tickets live in Jira, so issue handling cannot stay inside
`scm.Provider`. Jira also differs in ways the core must not care about:
identities are account ids (Cloud) or user names (Data Center), comments
use wiki markup, and comment webhooks carry only part of the issue.

## Decision

### A tracker provider plugin

`pkg/plugin/tracker` defines a `Provider` (DESIGN §23):

```go
type Provider interface {
    Info() Info
    // ReadInbound verifies a webhook and returns what a person did on an
    // issue; ErrIgnoredEvent for anything else, ErrUnauthenticated for a
    // bad signature.
    ReadInbound(ctx context.Context, r *http.Request) (Event, error)
    // Comment posts body (Markdown: inline code and links) on an issue.
    Comment(ctx context.Context, issue IssueRef, body string) error
    // Link adds or updates a link on the issue, keyed by Link.ID.
    Link(ctx context.Context, issue IssueRef, l Link) error
}
```

An `Event` carries the delivery id, the kind (`labeled` or `commented`),
the sender's id, whether the sender is a bot, the labels added or the
comment, and the issue as it is now: key, tracker project, title, body,
URL, author and labels. The event kinds and their meaning are those of
ADR 0029; only the source differs.

The builtin `jira` provider talks to Jira Cloud and Data Center through
REST API v2, which both serve:

- auth: an API token with an account email (Cloud, Basic) or a personal
  access token (Data Center, Bearer), named by `tokenEnv` and read
  through the host (ADR 0038);
- webhooks must be signed: `X-Hub-Signature: sha256=<HMAC-SHA256 of the
  body>` with the webhook's secret (`webhookSecretEnv`); unsigned
  deliveries are refused. `X-Atlassian-Webhook-Identifier` is the
  delivery id, stable across Jira's retries;
- `jira:issue_updated` with `labels` in its changelog is `labeled`,
  `comment_created` is `commented`; everything else is ignored;
- the issue is read back through the API (`GET /issue/<key>`), because
  comment webhooks omit the description and labels;
- the sender is the account id (Cloud) or user name (Data Center); events
  from apps (`accountType: app`) or from the token's own account are bots;
- comments are converted to wiki markup; links are remote issue links
  (`POST /issue/<key>/remotelink`) whose `globalId` is `Link.ID`, so
  posting again updates them.

Tests use an in-memory `jiratest` API.

### Projects name their tracker

```yaml
kind: Project
spec:
  repo: {provider: github, url: https://github.com/acme/billing}
  tracker: {provider: jira, project: BILL}
```

The server configures providers like SCMs: `trackers: {jira: {url,
email, tokenEnv, webhookSecretEnv}}`. Webhooks arrive at the same address
as SCM webhooks, `/hooks/<provider>/<project>`: a name configured as both
an SCM and a tracker is refused at start-up. An event whose issue belongs
to another tracker project than `spec.tracker.project` is rejected, so a
webhook pointed at the wrong project cannot start runs there.

### One issue flow for every source

The core handles a tracker event exactly like a GitHub issue event
(ADR 0029): `/bloomery run <workflow>` and `/bloomery link <code>`
comments, labels named by `spec.triggers.issue.label`, the sender's
identity link, project authorization and separation of duties, templates
over `issue` (`issue.number` is the Jira key), and an idempotency key of
`<provider>:<delivery id>:<workflow>`. Replies go to the issue through
`Comment`. People link a Jira account with `bloomery identity link jira
--login <account id>`; `/bloomery` alone replies with the sender's id.

### Tickets follow their runs

A run started from a tracker issue records the issue in `tracker_issues`
in the transaction that creates the run. A background loop in every
server process keeps the ticket current:

- a link to the run (`<publicURL>/runs/<id>`), titled with the workflow
  and its status, marked resolved when the run ends;
- a link to each merge request the run opens;
- when the run ends, one comment with the outcome, the merge requests,
  and the run page, where its evidence can be exported and verified.

Rows are claimed with `SKIP LOCKED`. The loop compares what the ticket
should show with what it last wrote and calls the tracker only when they
differ; links are upserts, so a crash repeats at most a link update or the
final comment (at least once, like merge request comments). Failures are
retried with backoff; after ten attempts the row is closed with the error.
Every final comment is audited as `tracker.comment` and emitted as
`dev.bloomery.tracker.commented`.

Runs started from GitHub issues keep their single reply; tracker sync is
for providers that implement `tracker.Provider`.

## Consequences

- A team keeps its Jira process: label a ticket or comment `/bloomery run
  fix-bug`, and the ticket shows the run, the merge request and the
  outcome, attributed to the person who asked.
- Jira transitions (moving a ticket to "In Review") are not made: they
  differ per Jira workflow. A workflow that wants them can call an
  action; that is left for later.
- **A ticket's description is untrusted input**, as in ADR 0029: whoever
  starts the run chooses to act on it, and sandboxes, budgets and human
  gates contain it.
- GitLab issues can later implement `tracker.Provider` too; GitHub keeps
  its issue support in `scm.Provider` for now.

## Alternatives considered

- **Adding Jira as an `scm.Provider`.** It would have to stub tokens,
  merge requests and branches, and a project has one repository provider.
- **One webhook for the whole Jira instance, routed by project key.**
  Fewer webhooks, but a Jira project may feed several Bloomery projects;
  routing by Bloomery project keeps one meaning per URL and matches SCM
  hooks. A JQL filter on each webhook keeps deliveries narrow.
- **Polling Jira with JQL.** No webhook setup, but slower, heavier, and
  the actor would be whoever the filter matched, not who acted.
- **Posting a comment on every status change.** Noisy; a link that
  updates in place shows the state, and one comment marks the end.
