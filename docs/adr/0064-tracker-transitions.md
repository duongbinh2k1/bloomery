# 0064 — Tickets move through their workflow with the run

- Status: Accepted
- Date: 2026-12-13
- Builds on: ADR 0039 (issue trackers)

## Context

ADR 0039 keeps a Jira ticket in step with the run it started: a link to
the run and its merge requests, and one comment at the end. The ticket's
status does not change, so a team that tracks work on a board still moves
it by hand to "In Progress", "In Review" and "Done", and the board lags
behind what Bloomery is doing. ADR 0039 left transitions out because they
differ per Jira workflow.

Jira moves an issue only through a transition its workflow allows from the
issue's current status. `GET /rest/api/2/issue/{key}/transitions` lists
them, each with the status it leads to (`to`), and lists none to an
account without the *Transition issues* permission; `POST` to the same
path with `{"transition": {"id": …}}` takes one and answers 204, or 400
when the transition needs a field the request does not set or a validator
refuses it ([Jira Cloud REST API v2, Issues](https://developer.atlassian.com/cloud/jira/platform/rest/v2/api-group-issues/)).
Transition ids and names are specific to a workflow, but status names are
what teams see on their boards.

## Decision

1. **Configured by status, per project.**

   ```yaml
   kind: Project
   spec:
     tracker:
       provider: jira
       project: BILL
       transitions: {started: In Progress, review: In Review, succeeded: Done, failed: To Do}
   ```

   Four stages, each optional: `started` (the run was created), `review`
   (it opened its first merge request), `succeeded`, and `failed` (failed
   or cancelled). A stage without a status moves nothing.
2. **Frozen when the run starts.** The transitions are stored with the
   run's `tracker_issues` row in the transaction that creates the run
   (migration 0030), like the rest of a run's configuration; changing the
   project later does not move tickets of runs already started.
3. **Forward only, once per stage.** The sync loop of ADR 0039 computes
   the stage from the run's status and its merge requests, and moves the
   ticket only when the stage is past the last one it reached
   (`shown_stage`). A ticket never moves back, and a ticket someone moved
   by hand is not moved again for the same stage. A run that succeeds
   before the loop saw its merge request goes straight to `succeeded`.
4. **Provider contract.** `tracker.Provider` gains
   `Transition(ctx, issue, status) error` (DESIGN §23): move the issue to
   the status named `status`, compared case-insensitively, through a
   transition allowed from where it is; an issue already there is left
   as it is; `ErrNoTransition` when no transition reaches the status or
   the tracker refuses it. The `jira` provider reads the issue's status,
   lists its transitions, takes the first whose `to.name` matches, and
   maps a 400 on the move to `ErrNoTransition`. The conformance suite
   checks each case.
5. **Order and failures.** Links first, then the transition, then the
   final comment, so a ticket says the run ended only after it moved. A
   failed call is retried with the backoff of ADR 0039, and nothing after
   it happens until it succeeds. `ErrNoTransition` is not retried, since
   the workflow will not change on its own: the stage counts as reached
   and the sync goes on to the comment.
6. **Recorded.** A move is audited as `tracker.transition` with the event
   `dev.bloomery.tracker.transitioned`; a skipped one as
   `tracker.transition.skipped` with `dev.bloomery.tracker.transition_skipped`
   and the reason, so an event sink can alert on a workflow that no
   longer matches. Both carry the run, provider, issue, stage and status.

## Alternatives

- **Transition ids in the project.** Exact, but a project with several
  issue types or a changed workflow would need several ids per stage, and
  nobody knows them by heart.
- **An action node that moves the ticket.** Works per workflow, but every
  workflow would repeat it, and runs that fail early would never reach it.
- **Moving back when a run restarts.** A ticket's status is also moved by
  people; moving it backwards would fight them.

## Consequences

- A Jira workflow without a transition from the ticket's status to the
  configured one leaves the ticket where it is and records why; the run
  is not affected.
- The token's account needs the *Transition issues* permission in the
  Jira project, and transitions with screens that require fields cannot
  be taken.
- Only Jira implements `tracker.Provider`; a GitLab tracker would map
  stages to labels or to closing the issue.
