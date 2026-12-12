# 0043 — Roles from identity provider groups

- Status: Accepted
- Date: 2026-12-12

## Context

Every role list in Bloomery names users: `Organization.spec.admins`,
`Unit.spec.admins`, a project's `owners`, `members`, `viewers` and
`jobRoles`, and the `owners` of a Skill or McpServer. ADR 0021 reads only
the user name from the OIDC ID token. An organization that already keeps
teams in its identity provider (Okta, Entra ID, Keycloak, Google) has to
copy every membership into YAML and keep it in step by hand. When someone
changes team or leaves, their Bloomery roles stay until somebody edits
each list.

How other tools do it:

- **Argo CD** reads a groups claim from the token (`scopes: [groups]`)
  and its RBAC binds a group name to a role (`g, my-team, role:admin`).
  Group names must match what the provider sends exactly: Keycloak sends
  `/team` with a slash, and Entra ID sends group object ids.
- **Grafana** and **GitLab** recompute team memberships from the
  provider's claims at each sign-in. A membership removed in the provider
  only disappears at the next sign-in, which is why GitLab adds SCIM:
  the provider pushes changes and deprovisions users.
- Entra ID leaves the groups claim out of the token when a user is in too
  many groups ("overage") and names an endpoint to query instead. Argo CD
  does not follow it; it reads the token and the userinfo endpoint only.

Two gaps follow for Bloomery. A group seen at sign-in must also apply to
requests that carry no ID token: personal API tokens, scheduled runs that
start as a user (ADR 0036), and approvals from chat or SCM identities
(ADR 0029, 0037). And it must not apply forever after the provider
removed it.

## Decision

### `group:<name>` in every role list

A role list entry `group:<name>` matches every user in that identity
provider group. It is accepted in org and unit `admins`, project
`owners`, `members`, `viewers` and `jobRoles`, and Skill and McpServer
`owners` (beside the existing `unit:` and `project:` entries). User ids
cannot contain `:`, so the two never collide. The name is matched exactly,
case included, as the provider sends it. One function,
`authz.Subject.In(list)`, decides whether a subject is in a list; every
role check uses it.

### Memberships are stored, with an age limit

- `auth.oidc.groupsClaim` names the claim (for example `groups`); unset,
  no groups are read. The value is a list of strings or one string. When
  the ID token does not carry the claim, the userinfo endpoint is asked.
  Entra ID's overage is not followed: configure the app to send group ids
  or only the groups assigned to the application.
- At each OIDC sign-in the user's memberships from that source are
  replaced in table `user_groups` (user, group, source, synced at, expires
  at), in one transaction with an audit entry and a `user.groups.synced`
  event listing the groups added and removed. At most 500 groups are kept;
  more is logged and the rest dropped in sorted order.
- A membership expires `auth.oidc.groupsMaxAge` after the sign-in that
  saw it (default 24h). Every role check reads the user's unexpired
  memberships, whatever the credential: a browser session, an API token, a
  scheduled run or a chat approval. So a person removed from a group in the
  provider loses its roles within `groupsMaxAge` at most, and someone who
  uses only an API token must sign in again within that window to keep
  roles that come from groups. Roles listed by user name are unaffected.
- `WhoAmI` returns the caller's current groups, so a user can see why a
  check passed or failed.

### Who is told about an approval

A chat mention (ADR 0037) goes to the users holding the approver role. A
`group:` entry there means the users with an unexpired membership of that
group: people the provider has not yet shown to Bloomery are not
mentioned, though they may still approve once signed in.

### SCIM is the next step

SCIM 2.0 provisioning (`/scim/v2/Users`, `/Groups`) is not built here. It
will write memberships with source `scim` and no expiry, and deactivating
a user will revoke their sessions and API tokens. Its design (endpoint
authentication, which attributes are kept) gets its own ADR.

## Consequences

- An organization binds roles to its existing teams once, in resources,
  and moves people between teams in the identity provider.
- A removed membership can grant roles for up to `groupsMaxAge`. Lower it
  where that matters, and use SCIM once it exists.
- A user who never signs in through OIDC (users file, a service account
  with an API token) never has groups.
- Policy, separation of duties and the frozen run snapshot are unchanged:
  groups only decide who holds a role.
