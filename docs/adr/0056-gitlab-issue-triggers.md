# 0056 — GitLab issue triggers

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0029 starts runs from issue labels and `/bloomery` comments, but only
the `github` SCM provider maps its webhooks to `scm.InboundEvent.Issue`.
GitLab sends the same facts in its own shapes
([webhook events](https://docs.gitlab.com/user/project/integrations/webhook_events/)):

- An **Issue Hook** (`object_kind: issue`) on every change to an issue.
  A label change is reported as the label sets before and after
  (`changes.labels.previous` and `.current`), not one event per label as
  GitHub's `issues` `labeled` action does. One update, from the label
  dropdown or a `/label ~a ~b` quick action, can add several labels.
- A **Note Hook** (`object_kind: note`) for comments on issues, merge
  requests, commits and snippets (`noteable_type`), on creation and edit
  (`action`), including system notes (`system: true`).
- Confidential issues and their comments go only to webhooks that enable
  the separate confidential triggers; GitLab names the event after the
  trigger, so the header is `Confidential Issue Hook` or
  `Confidential Note Hook`.
- Payloads name the issue's author by id only, and carry no flag for
  bot users.

`scm.IssueEvent.Label` holds a single added label, so a GitLab update
that adds `bloomery` and `ui` at once could not tell the core about both.

## Decision

1. **`scm.IssueEvent.AddedLabels []string` replaces `Label`.** GitHub's
   provider fills it with the one label of its event; GitLab's with every
   title in `current` that is not in `previous`. The core already matched
   triggers against a list of added labels (tracker events, ADR 0039); it
   now reads this field. On the plugin protocol `IssueEvent` gains
   `repeated string added_labels = 12`. `label = 10` stays: a host reads
   it when `added_labels` is empty (a plugin built before this ADR), and
   the plugin side still fills it when exactly one label was added (a
   host built before this ADR).
2. **The `gitlab` provider maps:**
   - `Issue Hook` and `Confidential Issue Hook` with `object_kind: issue`
     whose labels gained at least one title → `IssueLabeled`. Any action
     counts, so an issue opened with the label starts the workflow, as on
     GitHub. Label removals and changes that touch no label are ignored.
     Work items of other types (`object_kind: work_item`) are ignored.
   - `Note Hook` and `Confidential Note Hook` with `object_kind: note`,
     `noteable_type: Issue`, not a system note, `action: create` (or no
     action, from versions that only sent new comments) → `IssueCommented`.
     Comments on merge requests, commits and snippets and edited comments
     are ignored.
   - The issue's URL comes from the issue (Issue Hook) or the note's URL
     without its `#note_<id>` fragment (Note Hook). The author's username
     is the sender's when the ids match, otherwise `GET /users/:id`; a
     user GitLab no longer has (404) leaves it empty, any other failure
     fails the delivery so GitLab retries it.
   - `X-Gitlab-Token` is checked first, as for every GitLab event, and
     `X-Gitlab-Event-UUID` is the delivery id.
3. **Confidential issues are treated like public ones,** as GitHub's
   provider treats issues of private repositories: GitLab only sends them
   to a webhook whose owner enabled the confidential triggers, which is
   that owner's decision to let Bloomery read them. Replies go on the same
   issue.
4. **`SenderIsBot` stays false for GitLab.** Payloads have no such flag,
   and looking every sender up would cost a call per comment. Loops cannot
   happen: Bloomery's replies never start with `/bloomery` and it adds no
   labels; a bot account starts nothing unless someone links it.

## Alternatives

- **Keep `Label` and report only the first added label.** A trigger label
  added together with another would be missed or not, depending on order.
- **Add `AddedLabels` beside `Label`.** Two fields that say the same thing
  invite providers to fill one and the core to read the other. The plugin
  API is `v1alpha1`; only the wire keeps the old field, for compatibility.
- **Fetch the issue through the API for every event.** It would give the
  author and URL in one shape, but adds a call per comment for fields the
  payload mostly carries.
- **Skip confidential issues.** Safer by default, but the confidential
  triggers are off unless enabled, so skipping would only stop the people
  who chose to send them.

## Consequences

- External SCM plugins written in Go against `pkg/plugin/scm` set
  `AddedLabels` instead of `Label` (listed under Changed in the
  changelog); built plugins keep working.
- A GitLab webhook for issue triggers enables the issue events (**Work
  item events**; **Issues events** in older versions) and **Comments**,
  and their confidential variants if wanted, besides **Pipeline events**
  and **Merge request events**.
- Each labeled issue or issue comment whose author is not the sender
  costs one `GET /users/:id`.

## Update (2026-12-22): the delivery id is `Idempotency-Key`

GitLab documents `X-Gitlab-Event-UUID` as shared by recursive webhooks
(one webhook's effect triggering another), so a distinct event could be
dropped as a duplicate. The delivery id is now `Idempotency-Key` (GitLab
17.4 and later, the same across retries of one delivery), and the event
UUID only when that header is missing. A project hook and a group hook that
both point at Bloomery are two deliveries, so register only one of them.
