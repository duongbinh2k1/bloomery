# 0059 — Reviewer attention

- Status: Accepted
- Date: 2026-12-12

## Context

A human approval is only worth what the reviewer looked at. `approvals`
records who decided, the decision, a comment, the time and the role (ADR
0040), and the process metrics have one figure about people: the
project's median approval wait (DESIGN §22.2). Nothing shows a step that
is approved in seconds, in batches, without a word, and nothing lets an
organization ask for more.

Approvals are recorded on four paths: `InboxService.Approve`/`Reject`
(API, CLI, web Inbox), `SubmitForm` for a node with a form, the chat
buttons of ADR 0037, and the review of protected changes (ADR 0040). All
four reach one function, `runs.Service.decide`, which checks the job
role and separation of duties and inserts the row with its audit entry
and outbox event in one transaction.

What started the wait was not recorded precisely. A human node's
`started_at` is when it began waiting, but a task node waiting for review
of its protected changes keeps the `started_at` of its agent work, so the
Inbox showed such an item as waiting since the agent started.

## Decision

### When the clock starts

`node_instances.waiting_since` is new: the applier sets it, once per
visit, in the transaction that moves the visit to `waiting_approval`.
That moment starts the clock for both the minimum review time and the
time to decide. It is when the request becomes visible anywhere: the
Inbox lists it, the chat notifier picks it up, `inbox list` shows it.

The clock does not start when a person first sees the request. The
server cannot know that for the chat message, the e-mail or webhook an
EventSink sent, or a CLI user who decides from a run id; and a "seen"
record written by whichever client reads the request first is one a
script can write too. `waiting_since` is the one time every path shares,
and it cannot be set by the person deciding.

Migration 0028 fills `waiting_since` for earlier visits: `started_at` for
human nodes, and the end of the last task for task nodes that waited for
review, the closest recorded time. The Inbox's `waiting_since` now reads
the column, which corrects the protected-change items.

### Two policy fields

| Field | Operator | Effect |
|---|---|---|
| `approval.minReviewSeconds` | `floor` (the highest wins) | An approval is refused until this many seconds after `waiting_since`. |
| `approval.commentRequired` | `stickyTrue` | An approval without a comment (blank after trimming) is refused. |

The run's effective policy, frozen in its snapshot, decides; approvals
are not tasks, so the Node layer of §10 does not apply. `checkAttention`
runs in `decide` after the authorization, role, form and idempotency
checks and before the insert, so it covers every path above, and
repeating a decision already recorded stays a no-op. A refusal is
`POLICY_VIOLATION` (Connect `FailedPrecondition`) naming the field and
the node; a refusal for time says how many seconds are left, rounded up.
Nothing is recorded, audited or evented for a refused attempt.

Rejections are never held back. A rejection stops a change, the safe
direction, and every rejection already needs a comment (DESIGN §11.3).
Forms count as approvals: their values do not replace the comment.

The chat message of a node under `approval.commentRequired` shows an
Approve button that opens a dialog for the comment, as Reject does
(`chat.Approval.CommentRequired`, a field added to the chat plugin
interface). Without it, approving from chat would always be refused. A
decision from chat that comes too soon gets the same refusal, as a
private reply.

### Per-approver metrics

`MetricsService.ApproverMetrics` takes the process metrics filter
(project, workflow, pack, runs created in a period) and returns, for each
person who decided on those runs and their subflows:

- decisions, approvals and rejections; reject rate per decision;
- time to decide: the median seconds from `waiting_since` to the
  decision, over decisions whose visit has a `waiting_since`;
- approvals without a comment, per approval;
- approvals in quick succession, per approval: an approval recorded less
  than 60 seconds after the same person's previous decision (approve or
  reject) on any node of any run, inside the filter or not. 60 seconds is
  less than it takes to open another request, see what it is about and
  decide, so a series of them means decisions taken from a list; the
  threshold is a constant, returned with the result
  (`quick_succession_seconds`), not a setting.

Subflow decisions belong to the top-level run that called them, as the
filter selects top-level runs (ADR 0044). People are listed by name: no
sorting by score, no totals per person beyond these counts. The web UI's
Metrics page shows them below the process metrics, under a line that says
what they are for, with totals across all approvers first.

### Org-admins only

`authz.ActionApproverMetrics` (`metrics.approvers`) is allowed to
org-admins only, for every scope, including a project's own. Project
owners keep their process metrics but cannot see how each colleague
decides: the figures are for whoever tunes the approval steps of the
organization, not for rating people. The web page asks for them only
when the user is an org-admin.

### No OpenTelemetry export

Bloomery exports traces but no metrics yet (DESIGN §22.1, BACKLOG). When
it does, per-approver figures will not be among them: an OTLP backend
does not apply Bloomery's authorization, so a `user` attribute would make
them readable by everyone with access to the monitoring system, and a
label per person is unbounded cardinality. Aggregates without a person
(refused approvals by reason, say) may be exported then.

## Consequences

- An organization can ask for a comment with every approval and a
  minimum time before one, and the refusal explains itself on every
  path, including chat.
- A step that is approved in seconds without a word shows up, for the
  people who can change the step.
- A reviewer who already looked at the change elsewhere (a merge request,
  a call) still waits for `minReviewSeconds` from when the request
  appeared; the value should be small enough for that.
- `waiting_since` gives the Inbox the right time for protected-change
  reviews.
- One migration (0028), one sqlc query, one RPC, one authz action, a
  field on `chat.Approval`.

## Alternatives considered

- **Start the clock when a person first opens the request.** Needs a
  write on every read, is not available for chat, e-mail or the CLI, and
  is written by the client being measured. Rejected.
- **Also delay rejections.** Holds back the safe decision. Rejected.
- **Quick succession relative to `minReviewSeconds`.** Ties a measurement
  to a setting that differs per run and is often unset. A fixed, stated
  threshold compares across projects. Rejected.
- **Count only decisions inside the filter for quick succession.** A
  person approving a batch across projects would look slow in each.
  Rejected.
- **Let project owners see their project's figures.** The people a
  project owner sees are their own team; the figures would rate them.
  Rejected; the project's process metrics remain theirs.
