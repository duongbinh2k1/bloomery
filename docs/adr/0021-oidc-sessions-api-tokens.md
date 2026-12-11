# 0021 — OIDC sign-in, browser sessions and personal API tokens

- Status: Accepted
- Date: 2026-12-11

## Context
M8 adds a browser UI. DESIGN §11.1 requires OIDC in production and scoped,
expiring personal tokens, but leaves open how a browser stays signed in, how
cookie-authenticated API calls are protected from cross-site requests, and
how the UI is used in development without an identity provider.

## Decision
- **Three credentials, one subject.** The middleware accepts, in order:
  `Authorization: Bearer` with a users-file token (ADR 0011) or a personal
  API token (`blp_…`), then the `bloomery_session` cookie. All map to the
  same user id, so role bindings in resources are unchanged.
- **Sessions are server-side.** A random 32-byte id in an HttpOnly,
  SameSite=Lax cookie (Secure behind HTTPS); the database keeps its sha256,
  user, method and expiry (default 12h), so sign-out and revocation are
  immediate. Personal tokens are stored the same way, default 30 days, at
  most 365, listed and revoked only by their owner.
- **CSRF.** A cookie authenticates only a POST with a Connect/JSON/proto
  content type and, when present, an `Origin` matching the host. Browsers
  cannot send those cross-site without a CORS preflight, and the server
  grants none.
- **OIDC.** Authorization code flow with PKCE (S256) and a nonce, via
  `coreos/go-oidc`. State, verifier, nonce and the return path live in a
  short-lived cookie scoped to `/auth/`; the return path must be a local
  path. The user id is a configurable claim (default `preferred_username`),
  lower-cased, and must be a valid id. The client secret comes from an
  environment variable; public clients may omit it.
- **Token sign-in.** `auth.tokenLogin` lets a browser exchange a pasted
  token for a session. `bloomery dev` turns it on so the UI works without an
  identity provider; production leaves it off.
- Token and session creation and revocation are audited (once an
  Organization exists) and emit `dev.bloomery.token.*` / `session.*` events.

## Consequences
- The UI needs no token handling in JavaScript; the CLI keeps bearer tokens.
- A stolen session cookie is bounded by its lifetime and sign-out.
- Group-to-role mapping from OIDC claims is not in v0.1: roles stay in
  resources, keyed by the username claim.

## Alternatives considered
- Signed stateless session cookies: no lookup, but no immediate revocation.
- Bearer tokens in browser storage: exposed to XSS, and every request needs
  JavaScript to attach them.
- A CSRF token header: works, but the content-type and Origin rule already
  covers Connect clients without extra state.
