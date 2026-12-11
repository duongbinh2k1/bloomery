# 0028 — GitHub SCM provider

- Status: Accepted
- Date: 2026-12-12

## Context

v0.1 ships two SCM providers: `local` (tests and demos) and `gitlab`.
Most open-source users and many companies host on GitHub, and every
comparable tool starts from it. DESIGN §18.2 already defines the
provider contract (tokens, merge requests, comments, branch heads,
inbound webhooks); GitHub needs a provider that meets it without changes
to the core.

GitHub offers two kinds of credentials an organization would use:

- a token (fine-grained personal access token or a machine user's token),
  simple to set up but long-lived and tied to a person;
- a GitHub App, which mints installation tokens that expire after an
  hour, can be limited to one repository and a set of permissions, and
  acts as a bot rather than a person.

Neither can limit pushes to a branch prefix. GitHub's equivalents are
branch protection and rulesets on the default branch.

## Decision

Add a builtin `github` SCM provider (`plugins/scm-github`), importing only
`pkg/`.

**Configuration:** `{apiURL, tokenEnv, appId, privateKeyEnv,
webhookSecretEnv, ciApp, timeout}`.

- `apiURL` defaults to `https://api.github.com`. GitHub Enterprise Server
  uses `https://<host>/api/v3`.
- Secrets come only from environment variables named in the
  configuration:
  - `tokenEnv` (default `GITHUB_TOKEN`);
  - `privateKeyEnv` (default `GITHUB_APP_PRIVATE_KEY`), holding the App's
    PEM key;
  - `webhookSecretEnv` (default `GITHUB_WEBHOOK_SECRET`).

**Credentials:** setting `appId` selects App mode; otherwise token mode.

- *Token mode*:
  - the provider calls the API with the token;
  - `IssueToken` hands the same token to the runner, like GitLab's
    `service` mode.
- *App mode*:
  - The provider signs a short JWT (RS256, nine minutes) and looks up the
    installation for the repository. It caches the installation id per
    repository.
  - It then mints installation tokens limited to that one repository:
    - for its own API calls: `contents: read`, `pull_requests: write`,
      cached until five minutes before expiry;
    - per lease, for the runner: `contents: write` only, one hour.
  - An agent's push credential can therefore never open, approve or merge
    pull requests.
- In both modes `Info().BranchScopedTokens` is false; protect the default
  branch with a ruleset.

**Merge requests:**

- `OpenMergeRequest` opens a pull request.
- GitHub has no idempotency keys, so the key is kept as a hidden marker in
  the body. Open pull requests with the same head and base are searched
  first, as for GitLab.
- `MR.ID` is the pull request number.
- `CommentMergeRequest` posts an issue comment on the pull request.

**Inbound webhooks:**

- `X-Hub-Signature-256` must be the HMAC-SHA256 of the body under the
  webhook secret (constant-time comparison).
- `X-GitHub-Delivery` is the delivery id the server uses for replay
  protection.
- Events map to signals as follows:
  - `check_suite` with action `completed` from the app `ciApp` (default
    `github-actions`):
    - conclusion `success` → `ci.pipeline.succeeded`;
    - `failure`, `timed_out`, `cancelled`, `action_required` →
      `ci.pipeline.failed`;
    - other conclusions are ignored;
    - payload `{ref, sha, pipelineId, status}`, the same keys GitLab
      sends, so a workflow does not depend on the SCM.
  - `pull_request` with action `closed` and `merged: true` →
    `scm.mr.merged` with `{mergeRequest, sha}`.
  - `ping` and every other event are verified and ignored (202).
- Restricting `check_suite` to one app keeps the empty suites other
  installed apps create from failing or passing a run.

The signal names move from the GitLab plugin to `pkg/plugin/scm`, since
they are a contract every provider shares.

The runner sends any SCM token to git as HTTP Basic with a fixed user
name. GitHub authenticates tokens over HTTPS by the password alone, so the
runner needs no change.

## Consequences

- Projects can use `repo: {provider: github, url: https://github.com/o/r}`.
  Webhooks go to `/hooks/github/<project>`. Inbound hooks are routed by
  project, so each repository gets a repository webhook; the App's own
  single webhook stays inactive until hooks can be routed by repository
  (BACKLOG, with the trigger ADR).
- App mode needs no long-lived credential with write access. The private
  key stays on the server.
- Tests use an in-memory API (`githubtest`) that checks the App JWT
  signature and token permissions. The SCM conformance suite runs against
  it in both modes, in process and over gRPC. `TestRealGitHub` makes
  read-only calls when `GITHUB_TOKEN` and `GITHUB_TEST_REPO` are set.
- Not in this ADR: starting runs from an issue label or comment.
  - That is a new trigger concept for the core (who the run is attributed
    to, which workflow, inputs from the issue), not part of the provider
    contract.
  - It gets its own ADR. BACKLOG keeps it at priority 2.

## Alternatives considered

- **GitHub Actions `workflow_run` instead of `check_suite`.** It names a
  single workflow and so is more precise, but it covers Actions only. It
  would also leave the run waiting for one workflow when a repository has
  several. A check suite aggregates all of one app's checks on a commit.
- **Commit statuses.** These are legacy; Actions reports checks, not
  statuses.
- **One provider config per repository.** Installation lookup already
  resolves the right installation per repository, so one App config
  serves every repository it is installed on.
- **A Go GitHub client library.** It is a large dependency for a handful
  of REST calls and one JWT, and the GitLab provider already sets the
  pattern of a small hand-written client.
