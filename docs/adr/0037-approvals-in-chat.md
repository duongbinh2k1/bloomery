# 0037 — Approvals in chat

- Status: Accepted
- Date: 2026-12-12

## Context

A `human` node waits until people with the right job role approve it
(DESIGN §11.3). Today they learn about it only by opening the UI, running
`bloomery inbox list`, or subscribing an event sink. Approvals stall
because nobody is told. Teams live in Slack or Teams; the request should
reach them there and be decidable there.

A decision made in chat must stay as trustworthy as one made through the
API:

- the person clicking must be a known Bloomery user, so job roles and
  separation of duties apply (§11.2);
- the request must be authentic (not forged by someone posting to the
  callback URL);
- a stale message must not approve a later visit of the same node (a
  rejection loops back, and the node waits again).

DESIGN §8.2 names a `notify.slack` action, which would make every
workflow add notification nodes by hand; nothing implements it.

## Decision

### A chat provider plugin

`pkg/plugin/chat` defines a `Provider` (DESIGN §23):

- `Post(ctx, channel, Approval) (MessageRef, error)` and
  `Update(ctx, MessageRef, Approval) error` render an approval request:
  run, workflow, node, the role and how many approvals are needed, who
  decided what, the state (`waiting`, `approved`, `rejected`, `closed`),
  people to mention, and a link to the run under `publicURL`.
- `ReadInbound(ctx, r) (Interaction, error)` verifies a callback and
  returns what the person asked: `approve`, `reject` (with a comment),
  `link` (with a code) or `help`, with their provider user id and the
  approval it is about. `ErrHandled` means the provider answered by
  itself, for example by opening a dialog to collect a rejection comment.
- `WriteReply(ctx, w, Interaction, Reply)` answers the person privately,
  in whatever way the provider's protocol allows.

The builtin `slack` provider uses a bot token (`chat:write`) and the app's
signing secret, both from the environment. It checks `X-Slack-Signature`
(`v0`, HMAC-SHA256 over `v0:<timestamp>:<body>`) and rejects timestamps
more than five minutes old. Messages use Block Kit with Approve and Reject
buttons; Reject opens a modal that requires a comment, because a
rejection's comment becomes the feedback of the node the run returns to.
Replies are ephemeral. `/bloomery link <code>` links an identity,
`/bloomery` alone tells people their member id and the command to run.
Tests use an in-memory `slacktest` API.

### Projects choose a channel

```yaml
kind: Project
spec:
  chat: {provider: slack, channel: C0123456789}
```

Configuration is read when a request is posted, so moving a project to
another channel needs no new runs. The server configures providers like
SCMs: `chat: {slack: {botTokenEnv, signingSecretEnv, apiURL}}`.

### The server posts and keeps messages current

A background loop in every server process:

- posts one message per visit of a `human` node waiting for approval in a
  project with `chat`. The visit is claimed with a row lock in
  `chat_messages`; a crash between posting and committing can post twice
  (at least once, like merge request comments);
- updates the message when its rendering changes (an approval arrives,
  the node is decided, the run is canceled), and stops once the visit is
  no longer waiting;
- retries a failed call with backoff and gives up (closing the row with
  the error) when the channel is gone or after ten attempts.

The first post is audited (`chat.post`) and evented
(`dev.bloomery.approval.posted`); updates are not, since they only
re-render state that is audited already.

Approvers are mentioned when their identity is linked. A node with a
form gets a message without buttons and a link to the UI: forms need the
UI to fill in.

### Decisions go through the inbox

Callbacks arrive at `POST /chat/<provider>` (public: the provider
authenticates them). The sender's provider user id must be linked to a
Bloomery user through identity links (ADR 0029, provider `slack`); the
decision is then `Approve` or `Reject` as that user, with every check the
API applies (membership, job role, separation of duties, comment
required). The approval names its visit: a message for an earlier visit
is answered "out of date" and decides nothing. Errors are told to the
clicker privately.

Linking reuses ADR 0029: `bloomery identity link slack --login <member
id>` issues a code, and `/bloomery link <code>` in Slack proves the
member id, because Slack signs the command with the sender's id.

## Consequences

- Approvers are told where they work and can decide in one click; the
  audit trail and evidence are the same as for API decisions.
- People link their Slack identity once; until then a click replies with
  how to link.
- Messages may be posted twice after a crash.
- A provider entry serves one Slack app installed in one workspace: member
  ids are linked without a workspace id, so an app distributed to several
  workspaces would need the team id in the link.
- Microsoft Teams, Google Chat and external chat plugins (gRPC) are not
  built; the interface is neutral and they are on the backlog.
- Other notifications (a failed run, a blocked budget, a rejected
  schedule) are not posted yet; event sinks carry them.

## Alternatives considered

- **A `notify.slack` action node.** Every workflow would have to add
  notification nodes, and an action cannot be clicked back into a
  decision.
- **An event sink that posts to Slack.** Sinks see events, not run state;
  they cannot update a message as approvals arrive, and the decision path
  would still need the callback and identity parts.
- **Mapping Slack users to Bloomery users by email.** Not every IdP user
  has their Slack email, and a Slack admin could change an email to
  impersonate someone. A link proved by the person is the same rule as
  for SCM logins.
- **Signed links in the message (approve by opening a URL).** Anyone
  the message is forwarded to could decide, and URL previews may open
  them.
