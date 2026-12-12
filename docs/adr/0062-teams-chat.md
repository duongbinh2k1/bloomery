# 0062 — Approvals in Microsoft Teams

- Status: Accepted
- Date: 2026-12-13

## Context

ADR 0037 posts approval requests to a chat channel and takes decisions
from button clicks through the `chat.Provider` interface. Only Slack is
built. Many organizations run Microsoft Teams instead, and the BACKLOG
row "Chat: Teams, other notifications" asks for it.

A Teams provider must meet the same requirements as Slack:

- the callback is authentic;
- the clicker's id is stable and can be proved by them for an identity
  link (ADR 0029);
- a rejection, and an approval when the policy asks (ADR 0059), carries a
  comment;
- the provider shape and secret handling follow the Slack provider and
  ADR 0038.

## Decision

A builtin provider `teams` (`plugins/chat-teams`) acts as a Bot Framework
bot. It implements `chat.Provider` without changing the interface.

### Configuration

```yaml
chat:
  teams:
    appID: 00000000-0000-0000-0000-000000000000   # the bot's Microsoft App ID
    tenantID: 72f988bf-86f1-41af-91ab-2d7cd011db47
    appPasswordEnv: TEAMS_APP_PASSWORD             # default; client secret
    # serviceURL, tokenURL, openIDURL, timeout: optional
```

The client secret is named and read through the host each time a token
is fetched (ADR 0038), so it can come from a secret store and be rotated.
`Project.spec.chat.channel` is the Teams channel id
(`19:…@thread.tacv2`).

### Outbound: posting and updating cards

- The bot gets an access token with the OAuth client credentials grant
  and scope `https://api.botframework.com/.default`. The default endpoint
  is the configured tenant's
  `login.microsoftonline.com/<tenant>/oauth2/v2.0/token` (single-tenant
  registration); a multi-tenant registration sets `tokenURL` to the
  `botframework.com` tenant. Tokens are cached until five minutes before
  they expire.
- `Post` creates a conversation in the channel (`POST
  {serviceUrl}/v3/conversations` with `isGroup: true`,
  `channelData.channel.id` and `channelData.tenant.id`). The new thread's
  first activity is the card. The answer's `id` (conversation) and
  `activityId` become the `MessageRef`.
- `Update` replaces the activity (`PUT
  {serviceUrl}/v3/conversations/{conversationId}/activities/{activityId}`).
- `serviceUrl` defaults to the public global endpoint
  `https://smba.trafficmanager.net/teams/`. Government clouds set theirs.
- 404, and 403 (the bot is no longer in the team), map to
  `chat.ErrNotFound`, so the server stops retrying as it does for a
  deleted Slack channel.
- The activity carries the card and a `summary`, never `text`: Teams
  splits an activity that has both text and an attachment.

### The card

An Adaptive Card, version 1.5. All user-controlled text (titles, names,
comments, role names) goes into `TextRun`s of `RichTextBlock`s, which
are not rendered as Markdown. Mention markup is stripped from it, so it
cannot inject a link or a mention. Approvers are mentioned by their
Entra object id in `msteams.entities`. Only the id is known, so the
mention reads "approver" (numbered when there are several).

Buttons, while the visit is waiting and the node has no form:

- **Approve** is an `Action.Execute` with verb `bloomery.approve` and the
  `ApprovalRef` in `data`. When `CommentRequired` is set, Approve is an
  `Action.ShowCard` instead. It opens a form with a required
  `approveComment` input and the `Action.Execute`.
- **Reject** is always an `Action.ShowCard`, with a required
  `rejectComment` input and an `Action.Execute` with verb
  `bloomery.reject`.
- **Open run** is an `Action.OpenUrl` when `publicURL` is set.

`Action.ShowCard` plays the part of Slack's modal. Each form has its own
input id, so an approval never picks up text typed into the rejection
form, or the other way round. The server checks the comment as well, as
it does for every path (ADR 0059), so a client that skips
`isRequired` cannot bypass it.

### Inbound: authenticating activities

Activities arrive at `POST /chat/teams` with a bearer JWT from the Bot
Connector. `ReadInbound` accepts an activity only if all of these hold:

- the token verifies with `go-oidc` against the keys named by the
  OpenID metadata (`https://login.botframework.com/v1/.well-known/openidconfiguration`,
  re-read every 24 hours, and kept if a re-read fails; unknown key ids
  are fetched again). This
  checks the RS256 signature, issuer `https://api.botframework.com`,
  audience equal to `appID`, expiry, and `nbf` with five minutes of skew;
- the token's `serviceurl` claim is present and equals the activity's
  `serviceUrl`, which is the only address the bot replies to;
- `channelId` is `msteams`, and `channelData.tenant.id` is the configured
  tenant.

Otherwise it returns `chat.ErrUnauthenticated`.

An `invoke` named `adaptiveCard/action` with one of the two verbs maps to
`approve` or `reject`. The `ApprovalRef` comes from `value.action.data`,
and the comment comes from that verb's own input. `WriteReply` answers
in the invoke's HTTP response, which Teams shows only to the clicker:

- `{statusCode: 200, type: application/vnd.microsoft.activity.message, value: <text>}`;
- for a failure, `statusCode: 400` with `application/vnd.microsoft.error`.

Installs, member changes and other activities are `ErrIgnored`.

### Identity

The sender is `from.aadObjectId`, the person's Microsoft Entra object id.
It is a GUID, the same in every chat and channel of the tenant, and
mentions accept it. Identity links store it lowercased, as every login.
`from.id` (`29:…`) is specific to the bot and is not used.

To link, people send the bot `link <code>`, or `/bloomery link <code>`
as `bloomery identity link teams` prints it. They can send it in a
personal chat, or @mentioning the bot in a channel, because a bot in a
channel only receives messages that mention it. Any other message is
answered with their object id and how to link. These answers are reply
activities in the same conversation (`POST
{serviceUrl}/v3/conversations/{id}/activities/{id}`). The reply carries
the bot's token, so it is sent only when that `serviceUrl` is on the
configured Bot Connector's host, and no redirect is followed. Teams has no
ephemeral messages, so in a channel they are visible to the channel. The
guide therefore suggests the personal chat. The object id is not a
secret, and the link code is single-use and bound to that id.

Because ids are linked without a tenant, one provider entry serves one
tenant. Activities from another tenant are refused, the Teams
counterpart of ADR 0037's one-workspace limit.

### Built against fakes

No real tenant was available. `plugins/chat-teams/teamstest` fakes the
Entra token endpoint, the OpenID metadata and key set (signing tokens
with its own RSA key), and the Bot Connector's create, update and reply
calls. Unit tests and the chat conformance suite run against it without
network access. The following follow the documentation below but have
not been tried against Teams:

- that Teams renders `Action.ShowCard` forms with required inputs inside
  `Action.Execute` cards as described;
- mention rendering of an Entra id with the text "approver";
- the shape of the create-conversation answer for channels (taken from
  the v3 page and the REST reference);
- the display of the invoke responses;
- the response time Teams allows for an invoke, which none of the pages
  read states.

Verification tests cover each check: a wrong issuer, audience, expiry,
`nbf`, signature key, `serviceurl` claim, channel and tenant are each
refused. Mutation checks on token validation, the verb-to-decision
mapping and the comment-required rendering were all caught by the
tests.

## Consequences

- Teams users get approval cards in a channel and decide with one click,
  or two with a comment, under the same checks as Slack and the API.
- Operators register an Azure Bot, upload a Teams app with the bot in
  team and personal scope, and install it in the team. These steps are in
  the operations guide.
- Key endorsements (the `endorsements` property of a key, naming the
  channels it may sign for) are not checked: `go-oidc` does not expose
  them. The audience, `serviceurl`, channel and tenant checks bind a
  token to this bot and to Teams.
- Token expiry has no leeway. A server clock that runs ahead rejects
  tokens near their end; Microsoft suggests five minutes of skew, which
  is applied to `nbf` only.
- Google Chat, a gRPC adapter for external chat plugins, and other
  notices in the channel remain on the backlog.

## Alternatives considered

- **Action.Submit with `messageBack`.** Action.Execute is the Universal
  Action Model that Teams documents for bots. Its invoke has a typed
  response the provider can use to answer the clicker privately.
- **A task module (dialog) for the comment, like Slack's modal.** That
  needs a second invoke round trip (`task/fetch`, `task/submit`) and
  state carried through it. An inline `Action.ShowCard` form collects
  the comment in the same card with no extra state.
- **Hand-written JWT validation with `go-jose`.** That would also allow
  an endorsement check. `go-oidc` is already used for sign-in (ADR 0021)
  and covers the documented checks with less code.
- **Mapping users by UPN or email.** For the same reasons as ADR 0037: an
  admin can change them, and a link the person proves is the rule for
  every provider.

## References

Microsoft Learn pages read when writing this record:

- Authenticate requests with the Bot Connector API (OpenID metadata,
  issuer, audience, RS256, clock skew, `serviceurl` claim, endorsements,
  token endpoints and scope, daily key refresh):
  https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication
- Bot Connector API reference (create conversation and its
  `ConversationResourceResponse` with `id` and `activityId`, reply to
  activity, update activity):
  https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-api-reference
- Send proactive messages (global service URLs, using `serviceUrl` from
  incoming activities, installing in the team first, the update call,
  text and attachment split):
  https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/conversations/send-proactive-messages
- Proactive messages, Bot Framework v3 (creating a channel conversation
  with `isGroup` and `channelData.channel.id`, answer with `activityId`):
  https://learn.microsoft.com/en-us/microsoftteams/platform/resources/bot-v3/bot-conversations/bots-conv-proactive
- Use Universal Actions for Adaptive Cards (`adaptiveCard/action` invoke,
  schema version 1.5):
  https://learn.microsoft.com/en-us/microsoftteams/platform/task-modules-and-cards/cards/universal-actions-for-adaptive-cards/work-with-universal-actions-for-adaptive-cards
- Universal Action Model (invoke request and response shape, response
  types): https://learn.microsoft.com/en-us/adaptive-cards/authoring-cards/universal-action-model
- Card actions (`Action.ShowCard` shows a nested card; Execute sends input
  values merged with the action data; required inputs):
  https://learn.microsoft.com/en-us/microsoftteams/platform/task-modules-and-cards/cards/cards-actions
- Format cards (mentions in Adaptive Cards by Entra object id or UPN):
  https://learn.microsoft.com/en-us/microsoftteams/platform/task-modules-and-cards/cards/cards-format
- Channel and group conversations (bots receive channel messages only
  when @mentioned; mention markup in the text):
  https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/conversations/channel-and-group-conversations
- Conversation basics (`from.aadObjectId`, `channelData.tenant.id` in
  incoming activities):
  https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/conversations/conversation-basics
