# 0070 — SCM tokens are revoked when their lease ends

- Status: Accepted
- Date: 2026-12-13
- Amends: DESIGN §18.2, §23.1, §23.4, §28 (SCM credential leak); ADR 0068

## Context

A runner leasing a task with a repository gets a push token from
`scm.Provider.IssueToken`, outside the signed JobSpec (DESIGN §12). The
server never revoked it, although the threat model (§28) says it is
"revoked when the task finishes". What a token is worth after its lease
depends on the provider:

- `gitlab` in `projectToken` mode creates a project access token per lease
  that lives until the next day (GitLab expiry is a date);
- `github` with an App mints an installation token per lease that lives an
  hour;
- `gitlab` in `service` mode, `github` with a token and `bitbucket` hand
  out the configured token itself, which must outlive any lease; `local`
  has none.

A runner that lost its lease (it expired, the task or run was cancelled,
the task failed as `lost`) or finished its task could keep pushing to the
run branch until the token expired. This is the problem ADR 0068 solved
for gateway keys.

## Decision

1. **Interface.** `scm.Token` gets `ID`, and `scm.Provider` gets
   `RevokeToken(ctx, repo, tokenID) error`. The ID names the token for
   revocation and is not a secret: the server stores and logs it, never
   the value. An empty ID means there is nothing to revoke (configured
   tokens, `local`), so the server records nothing. The ID is per token,
   not a capability in `Info()`, because revocability depends on the mode
   and could change between tokens of one provider. `RevokeToken` is
   idempotent: a token already revoked, expired or deleted counts as
   revoked.
2. **Providers.** `gitlab` returns the project access token's id and
   revokes it with `DELETE /projects/:id/access_tokens/:token_id` (404
   counts as revoked); it does so in any mode, so tokens issued before a
   switch to `service` are still revoked. `github` in App mode revokes
   with `DELETE /installation/token`, which GitHub only accepts
   authenticated with the token itself (401 counts as revoked). The
   provider instance keeps the tokens it minted in memory until they
   expire, and the ID is the token's expiry and a random part, not derived
   from the token. Another instance (another server replica, or this one
   after a restart) cannot revoke it and answers the new sentinel
   `scm.ErrTokenNotHeld`, unless the ID's expiry has passed. `bitbucket`
   has no API to mint or revoke access tokens; its token has no ID.
3. **gRPC.** `SCMToken.id` and an RPC `RevokeToken` are added. A plugin
   built before them returns no ID, so the host never calls it; if asked
   anyway, its plain `Unimplemented` reads as `ErrNotSupported`, like
   `SetCommitStatus` (ADR 0060). `ErrTokenNotHeld` crosses the boundary by
   identity.
4. **Track every revocable token.** A new table `scm_tokens` records the
   provider, ID, task, lease, repository URL, expiry (NULL: none),
   `attempted_at` and `revoked_at`, written right after `IssueToken`. If
   the row cannot be written the token is revoked at once and the lease
   fails (it expires and is retried).
5. **A token lives while its lease does**, with the test of ADR 0068 (the
   task's `lease_id` differs, or its status is not `leased`/`running`).
   `CompleteTask` and a new lease of the task revoke its ended leases'
   tokens at once; the upkeep loop revokes the rest, oldest first, 64 per
   step. A token never tried comes first, then the least recently tried
   (`attempted_at`), so tokens that keep failing, or that another replica
   holds, do not hold up the others. Success sets `revoked_at`; a failure
   sets `attempted_at` and is retried; `ErrTokenNotHeld` is not an error,
   since the replica that issued the token revokes it in its own step.
   Tokens past their expiry are not tried.
6. **One upkeep loop.** `RunGatewayUpkeep` becomes `RunLeaseUpkeep`: each
   step revokes gateway keys and SCM tokens of ended leases and settles
   usage, each part doing nothing without its plugin; the loop runs when
   the server has a gateway or SCM providers.

Like `gateway_keys`, token rows are bookkeeping for a credential the
server issued: no audit entry or event. Existing tokens are not copied in:
their IDs were never recorded.

## Consequences

- A runner that loses or finishes its lease stops being able to push with
  a GitLab project token or a GitHub installation token within one upkeep
  step (15 s), or at once when the task completes or is leased again on
  the replica that issued it.
- A GitHub installation token is revoked only by the server process that
  minted it. If that process stops, its tokens live out their hour; with
  several replicas, the issuing replica revokes within a step or two.
- Configured tokens (GitLab `service`, GitHub token, Bitbucket) are not
  revoked: they are the server's own credential. Prefer `projectToken` or
  a GitHub App where a lease's token must not outlive it.
- A provider that keeps failing (for example a provider removed from the
  configuration) is retried until the token expires, logging an error each
  step.
