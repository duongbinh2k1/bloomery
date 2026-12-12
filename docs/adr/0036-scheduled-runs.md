# 0036 — Scheduled runs

- Status: Accepted
- Date: 2026-12-12

## Context

Some work recurs: upgrade dependencies every week, refresh docs every
night, re-run a scanner. Runs start only from the API, CLI, UI and issue
triggers (ADR 0029), so recurring work needs an external cron job holding
a Bloomery token.

Questions a schedule must answer:

- **Where it lives.** The starter pack ships `upgrade-deps` (ADR 0031).
  When to run it is the adopting project's choice, not the pack's; a
  pack that scheduled runs would start them in every project using it.
- **Who starts the run.** Starting a run needs project membership, and
  `run.triggeredBy` feeds separation of duties (DESIGN §11.2). ADR 0029
  rejected a service account for issue triggers because nobody would be
  accountable and separation of duties would silently pass.
- **Several replicas.** Every server replica runs background loops; a
  slot must start one run, not one per replica.
- **Downtime and slow runs.** A server down for a day must not start a
  burst of runs when it returns, and a run still going when the next slot
  comes must not pile up behind it.

## Decision

### Schedules belong to the project

```yaml
kind: Project
spec:
  schedules:
    weekly-deps:
      workflow: upgrade-deps       # the project's own or a pack's
      cron: "0 6 * * 1"            # five fields, or @hourly/@daily/@weekly/@monthly/@yearly
      timezone: Europe/Berlin      # IANA name, default UTC
      inputs: {target: all}        # literal values
```

Admission checks the name, the cron expression and the time zone.
`@every` is rejected: its slots depend on when the server started, so
replicas would not agree on them. The workflow and the inputs are checked
when the schedule fires, because a workflow may be applied after the
project.

### The project's author starts the run

The run's actor is the user who applied the project's current revision.
Applying a project that has schedules means accepting them, so that
person is accountable. Admins apply projects but may only start runs in
projects they belong to (DESIGN §11.2), so admission rejects a project
with schedules applied by someone who is not its member; otherwise every
slot would be refused. Authorization is still checked at each fire: if
the author can no longer start runs (their user was removed), the slot is
recorded as rejected and nothing runs. Separation of duties applies unchanged: the
author cannot approve their own scheduled runs. The run's audit entry
(`run.create`) names the schedule.

### One run per slot

A slot is a time the cron expression yields. Every replica ticks every 30
seconds and, for each schedule, takes the latest slot that is due and
newer than the schedule's last recorded slot (or than the project
revision, for a schedule that has never fired). The slot is claimed by
inserting `(project, schedule, slot)` into `schedule_fires` in the same
transaction that creates the run, so a slot starts at most one run even
with several replicas.

Each claimed slot records an outcome:

- `started`, with the run;
- `skipped`, when the run of the previous slot is still going;
- `rejected`, with the reason (workflow missing, inputs invalid, author
  not allowed).

Skipped and rejected slots are audited (`schedule.skip`,
`schedule.reject`) and emitted as `dev.bloomery.schedule.skipped` and
`dev.bloomery.schedule.rejected`, so a broken schedule is visible without
reading logs. Slots missed while no server ran are not replayed: only
the latest one fires.

### Inspecting schedules

`RunService.ListSchedules` and `bloomery schedule list --project P` show
each schedule with its owner, next slot and last outcome. Project viewers
may read them.

## Consequences

- Recurring work runs inside Bloomery with the same approvals, budgets
  and evidence as any run, attributed to a person.
- Re-applying a project changes who its scheduled runs belong to. This
  is the accountable choice, and the change is in the project's revision
  history.
- A schedule may start at most one run at a time.
- An outage loses the slots it covered except the latest.
- The run model is unchanged: a scheduled run is an ordinary run whose
  audit entry names its schedule.

## Alternatives considered

- **`spec.triggers.schedule` on the workflow, next to `issue`.** Pack
  workflows could not be scheduled without copying them, and a pack could
  start runs in every adopting project.
- **A `Schedule` resource kind.** One more kind, scope and set of
  permissions for what is a few fields of the project.
- **A service account as the actor.** Nobody accountable, and separation
  of duties would never match an approver (as in ADR 0029).
- **An explicit `runAs` user.** Whoever applies the project could make
  runs appear to come from someone else.
- **Idempotency keys instead of a fire table.** Keys are scoped to the
  actor, so a change of author between replicas could start a slot twice;
  the table also records skipped and rejected slots for inspection.
