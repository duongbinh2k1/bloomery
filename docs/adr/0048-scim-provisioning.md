# 0048 — SCIM provisioning

- Status: Accepted
- Date: 2026-12-12

## Context

ADR 0043 reads a user's groups at each OIDC sign-in. A membership removed
in the identity provider keeps granting roles for up to `groupsMaxAge`,
and someone who leaves the company keeps working API tokens, sessions,
scheduled runs and chat approvals until each expires or somebody edits
the role lists. Organizations expect the provider to push these changes:
SCIM 2.0 (RFC 7643, RFC 7644) is what Okta, Microsoft Entra ID, OneLogin
and JumpCloud speak.

What the providers send, in practice:

- Entra ID looks users up with `filter=userName eq "…"` (and
  `externalId eq`), deactivates by PATCHing `active` to false (with
  `"op": "Replace"` and, without a feature flag, the string `"False"`),
  reactivates with `active: true`, and rarely sends DELETE. Group
  membership arrives as PATCH `add` on `members` and `remove` on
  `members[value eq "<id>"]`; groups are found by `displayName`, which
  must be unique.
- Okta sends PUT for users from its App Integration Wizard and PATCH from
  catalogue apps, deactivates with `active: false`, and changes
  memberships with PATCH (or PUT of the full group).
- Both authenticate with a long-lived bearer token configured in the
  provider.

## Decision

### Endpoint

- `/scim/v2/` serves `Users`, `Groups` and `ServiceProviderConfig` when
  `auth.scim.tokenEnv` names a secret (read through the host, ADR 0038,
  so it can be rotated). Requests carry `Authorization: Bearer <secret>`,
  compared in constant time; user tokens and sessions are not accepted
  there, and the SCIM token is accepted nowhere else. One provider per
  server.
- Supported: create, read, replace (PUT), PATCH and DELETE of users and
  groups; list with `filter` using `eq` on `userName`, `externalId`
  (users) and `displayName`, `externalId` (groups), joined by `and`;
  `startIndex` and `count` (at most 200); `excludedAttributes=members`.
  PATCH `op` is case-insensitive; boolean values may be strings. Bulk,
  sorting, `/Schemas`, `/ResourceTypes` and `/Me` are not provided.
- Responses are `application/scim+json` with the SCIM error schema.
  Bodies are limited to 1 MiB.

### What is kept

- A user: id (UUID), `userName`, `externalId`, `displayName`, `active`,
  times. `userName`, lowercased as OIDC sign-in lowercases user ids, is
  the Bloomery user id: it must equal the OIDC `usernameClaim` value for
  the same person. It is unique ignoring case;
  a second one is refused with `uniqueness`. Other attributes (names,
  emails, phone numbers) are accepted and not stored.
- A group: id, `displayName` (unique), `externalId`, and its members by
  SCIM user id. `group:<displayName>` in a role list matches it.

### Effects

- Memberships are written to `user_groups` with source `scim` and no
  expiry, in the transaction that changes the group or user, with the
  ADR 0043 audit entry and `user.groups.synced` event. An inactive user
  has no SCIM memberships; reactivating restores them from the groups.
- Deactivating (`active: false`) or deleting a user, in that transaction:
  revokes all their API tokens and sessions, and removes their memberships
  from every source. Every role check then denies a deactivated user
  (`RBAC.Authorize`), whatever the credential: a static users-file token,
  a scheduled run, an approval from chat or an SCM comment. An OIDC
  sign-in of a deactivated user is refused. A deleted user is kept as a
  tombstone, hidden from SCIM reads, so stays blocked; creating the same
  `userName` again makes a new, active user.
- Renaming a user revokes what the old id held, as above, and moves the
  memberships to the new id.
- Every change is audited with actor `scim` and emits
  `dev.bloomery.scim.user.*` or `dev.bloomery.scim.group.*`; revoking a
  user also emits `dev.bloomery.user.revoked`.
- SCIM writes take one advisory lock, so concurrent requests from the
  provider cannot leave memberships out of step with the groups.

## Consequences

- Leaving the company in the identity provider ends access to Bloomery at
  once; changing teams changes roles at once.
- Roles granted to a user by name in YAML stay in YAML: SCIM only
  decides who exists and who is in which group.
- Without SCIM the ADR 0043 behaviour is unchanged.
