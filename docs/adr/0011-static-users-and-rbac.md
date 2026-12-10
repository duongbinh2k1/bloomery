# 0011 — Static users and scoped RBAC in v0.1

- Status: Accepted
- Date: 2026-12-10

## Context
M2 needs identities (who started a run, who approved) and the authorization
rules of DESIGN §11.2. OIDC is planned but not needed to prove the engine.
§11.2 names the system roles but not where their bindings live.

## Decision
- **Identity:** a users file (`id`, `token`, optional `roles: [org-admin]`)
  read by the server; callers send `Authorization: Bearer <token>`. Tokens are
  at least 24 characters, looked up by sha256 and compared in constant time.
  `bloomery dev` creates `.bloomery/users.yaml` (mode 0600, random tokens) for
  `admin` (org-admin), `alice`, `bob`, `carol`, `dave`, `erin`. The CLI takes
  `--token`, `$BLOOMERY_TOKEN`, or `--as <user>` (reads the dev users file).
- `bloomery server` refuses to start without `auth.usersFile` unless
  `auth.disabled` / `--insecure-no-auth` is set explicitly. The health service
  is the only unauthenticated endpoint.
- **Bindings live in resources:** `Organization.spec.admins` (org-admin),
  `Unit.spec.admins` (unit-admin over the subtree), `Project.spec.owners`,
  `members`, `viewers`. Anyone in `Project.spec.jobRoles` counts as a member.
  Users-file `org-admin` is the bootstrap for an empty installation.
- **Rules:** any authenticated user may read configuration; applying needs an
  admin role over the scope, or project-owner for project-scoped resources
  (but not the Project itself, which its unit's admins manage). Starting runs,
  signalling and deciding need project membership: admins without a project
  role may not (DESIGN §11.2). Approving also needs the node's job role and
  passes separation of duties, checked by the run service. Cancel: admins,
  project owners, or whoever triggered the run.

## Consequences
- The engine, inbox and audit see real user ids from M2 on.
- Role changes are ordinary resource applies, audited and versioned.
- OIDC later only replaces the identity step; bindings and rules stay.

## Alternatives considered
- A `RoleBinding` kind: more general, but no v0.1 need beyond the four fields.
- Header-based identity with no tokens in dev: simpler, but trains unsafe habits.
