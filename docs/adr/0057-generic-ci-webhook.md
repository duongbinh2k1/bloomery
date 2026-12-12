# 0057 — A generic CI webhook

- Status: Accepted
- Date: 2026-12-12

## Context

`wait` nodes take CI results as `ci.pipeline.succeeded` and
`ci.pipeline.failed` signals with the payload `{ref, sha, status}` (ADR
0035). The GitLab and GitHub SCM providers produce them from their own
webhooks at `POST /hooks/<provider>/<project>`. CI that lives outside the
SCM (Jenkins, Buildkite, TeamCity, a script) has no provider: today it
must call `RunService.SendSignal` with a Bloomery token, for one run id
it has to find, and a token that can signal can also do everything else
its user may do.

Constraints: the receiving side must not change `wait` nodes or the
engine; webhook secrets are named in configuration and read through the
host's secret stores, never written in a resource (ADR 0038); inbound
deliveries are deduplicated in `inbound_deliveries`, and signals are
recorded with audit and outbox in one transaction (DESIGN §21).

## Decision

### One more provider name under /hooks/

`POST /hooks/ci/<project>` accepts CI results for a project. `ci` is a
reserved provider name: the server refuses to start with an SCM or a
tracker configured under it. Results become the same `scm.InboundEvent`
the SCM providers produce and go through the same delivery code (delivery
id, signals to the project's running runs on the branch, audit
`run.signal` by `hook/ci`, event `dev.bloomery.signal.received`), so
wait nodes, `failOn` and the commit rule of ADR 0035 apply unchanged. A
project may use it with a repository on any SCM.

### The project names its secret

```yaml
kind: Project
spec:
  repo: {provider: gitlab, url: https://gitlab.example/shop.git}
  ci: {webhookSecretEnv: BLOOMERY_CI_SHOP}
```

`webhookSecretEnv` is a secret name, resolved on the server on each
request like every other secret: a store entry under `secrets.values`,
else the environment. One secret per project means a leaked secret lets
its holder report CI for that project only. The name must start with
`BLOOMERY_CI_` (schema pattern), so a project cannot name a secret meant
for something else, such as an SCM webhook secret that other people know.
A project without `spec.ci` answers 404, as an unknown project does.
The server refuses a value shorter than 16 bytes (500, logged), as it
does an unset one: both are its own configuration error, not the
caller's.

### Bloomery's own signature

The request is signed the way Bloomery signs its outbound webhooks
(DESIGN §21), now in `pkg/webhooksig` and shared by both:

```
Bloomery-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, t + "." + body)>
```

The server compares in constant time and refuses a `t` more than five
minutes from its clock (401). The signed pair (t, body) is the delivery
id, so a replay inside the window answers `202 {"duplicate":true}` and a
new request signs a new time. Several `v1` values are accepted, for
rotating a secret.

### A small, strict body

```json
{"ref": "bloomery/run-1a2b", "sha": "<40 or 64 hex>", "status": "succeeded",
 "name": "jenkins #42", "url": "https://jenkins.example/job/shop/42/"}
```

`status` is `succeeded` or `failed` (→ `ci.pipeline.succeeded` /
`ci.pipeline.failed`); other values are refused, as are unknown fields.
`ref` is a branch, with or without `refs/heads/`; a tag or an empty ref
is refused, since a result without a branch would reach every running
run of the project. `sha` must be a full commit id (lower-cased), so the
commit rule always applies. `name` (printable, at most 128 characters)
and `url` (http or https only, since failure messages show it) are
optional. Malformed bodies answer 400 after the signature is checked.

## Consequences

- Jenkins, Buildkite and others report CI with a `curl` step; they hold a
  per-project secret instead of a Bloomery token.
- Results count only for the commit the run last pushed, as for GitLab
  and GitHub.
- A CI that only sends its own fixed webhook format needs a step that
  maps it; Bloomery does not parse vendor formats.
- The outbound webhook sink's `Sign`/`Verify` moved to `pkg/webhooksig`;
  receivers written in Go import that package.
- Unauthenticated callers learn whether a project accepts CI results
  (404 or 401); project names are not secret.

## Alternatives considered

- **A static token header, like GitLab's `X-Gitlab-Token`.** Simpler for
  CI tools that can only add a fixed header, but it does not bind the
  body and every captured request can be replayed or altered for ever.
- **One server-wide CI secret in server.yaml.** One leak would let its
  holder report CI for every project, and adding a project would need a
  server change.
- **The secret value in `Project.spec`.** Resources are readable by
  project members and kept in revision history; secrets stay out of them
  (ADR 0038).
- **Vendor providers (`jenkins`, `buildkite`) parsing each tool's own
  notifications.** More code per tool, and those notifications rarely
  carry the run branch's commit in a reliable field; one documented body
  covers every tool.
