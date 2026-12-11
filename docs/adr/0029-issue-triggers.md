# 0029 — Starting runs from issues and comments

- Status: Accepted
- Date: 2026-12-12

## Context

Comparable tools start work where the request already lives. You label
a GitHub issue, comment `@agent …`, or assign it to a bot (OpenHands,
OneUptime, the Copilot coding agent). Bloomery can only start a run
through its API, CLI or UI.

Starting a run is an authorized act. It needs project membership
(DESIGN §11.2), and the starter becomes `run.triggeredBy`, which
`separationOfDuties` uses to stop people from approving their own work.
A webhook identifies a person only by their SCM login, which is not a
Bloomery user. Two shortcuts are unsafe:

- **Running every issue trigger as a service account.** Anyone who can
  label an issue could then start runs. The trigger would also never
  match an approver, so separation of duties would silently pass.
- **Letting an admin map logins to users.** Whoever controls the mapping
  could start runs as somebody else and then approve them.

## Decision

### Identity links

A Bloomery user links an SCM login to their account by proving control of
both:

1. `bloomery identity link github --login octocat` returns a one-time code.
   - The code expires after 15 minutes.
   - It is bound to the user, the provider and that login.
   - The server keeps only its hash.
2. The person comments `/bloomery link <code>` on any issue or pull
   request in a repository connected to a Bloomery project.
3. The webhook is verified by the provider, so its sender login is
   authentic.
   - If the sender is the login the code was made for, the link is stored
     and the code is used up.
   - The server replies on the issue.
   - The link is audited as `identity.link` and emitted as
     `dev.bloomery.identity.linked`.

Each user has at most one login per provider, and each login belongs to
at most one user. Anyone who copies a posted code cannot use it, because
it only works for the login it names.

Removing links:

- `bloomery identity unlink github` removes your own link.
- An org-admin may remove anyone's link to revoke access, but cannot
  create one.
- `bloomery identity list` shows your links (all links for an org-admin).

### Workflow opt-in

A workflow accepts issue triggers only when it declares
`spec.triggers.issue`:

```yaml
spec:
  inputs:
    requirement: {type: string, required: true}
  triggers:
    issue:
      label: bloomery            # optional: adding this label starts a run
      inputs:                    # ${{ }} templates over `issue`
        requirement: "${{ issue.title }}\n\n${{ issue.body }}"
```

- `issue` holds `{number, title, body, url, author, actor, labels}`.
- Templates are compiled at admission. They may only fill inputs of type
  `string`.
- Every required input must be covered.

### Starting a run

- A verified event is either a comment whose first line is
  `/bloomery run <workflow>`, or the label of a workflow being added to
  an issue.
- The event starts that workflow (for a label, every workflow of the
  project with that label).
- The actor is the user linked to the sender's login, so the usual
  authorization and separation of duties apply unchanged.
- The idempotency key is `<provider>:<delivery id>:<workflow>`, so a
  redelivered webhook starts nothing twice.
- An unlinked sender, a non-member, an unknown workflow or one without
  `triggers.issue` gets a reply on the issue saying why, and no run.
- Events whose sender is a bot are ignored, so replies cannot loop.

### Provider contract

These are additions only:

- `scm.InboundEvent.Issue` (`*scm.IssueEvent`): kind (`labeled` or
  `commented`), sender login, whether the sender is a bot, issue number,
  title, body, URL, author, labels, and the added label or the comment.
  An event carries either a signal or an issue.
- `Provider.CommentIssue(ctx, repo, number, body)` posts a reply.
  - `github` and `gitlab` implement it.
  - `local` returns `ErrNotSupported`.
- `github` maps `issues` (action `labeled`) and `issue_comment` (action
  `created`). GitLab's issue and note hooks are a follow-up: the contract
  is neutral, and the core does not change.

### Replies

Replies are best effort. They are posted after the run is committed and
link to `publicURL` (server config) when it is set. A failed reply is
logged; the run, its audit entry and its event are the record. Replies
are not state: storing and retrying them like merge request comments
would add a loop and a table for a convenience.

## Consequences

- A team can label an issue `bloomery` and get the reference process, with
  approvals, budgets and evidence, attributed to the person who asked.
- People link once per provider. Until they do, they get a reply that
  tells them how.
- **An issue body is untrusted input.** Anyone may write it, and it reaches
  agent prompts. The person who starts the run chooses to act on it, and
  sandbox egress limits, budgets and human gates contain the damage. The
  operations guide warns against applying labels to strangers' issues
  without reading them.
- Hooks are still routed by project. One webhook per GitHub App, routed by
  repository, stays on the BACKLOG.

## Alternatives considered

- **Mapping through OIDC claims.** This only works when the identity
  provider is the SCM, and many organizations use a separate identity
  provider.
- **Verifying links through a GitHub OAuth flow.** It is stronger UX, but
  it needs an OAuth app and a callback per provider. The comment proof
  reuses the verified webhook every provider already has.
- **Starting runs on issue `opened`.** Anyone can open an issue, so a
  member's deliberate act (a label or a command) is the trigger instead.
- **A Trigger resource kind.** This would be more general, but the only
  trigger today belongs to one workflow. A field on the Workflow keeps
  review and versioning with the workflow it starts.
