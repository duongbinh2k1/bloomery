# 0061 — Bitbucket Cloud SCM provider

- Status: Accepted
- Date: 2026-12-13

## Context

Bloomery has `local`, `gitlab` and `github` SCM providers. Bitbucket Cloud
is common in companies that already run Jira, and the BACKLOG row
"Bitbucket, Azure DevOps SCMs" asks for it. DESIGN §18.2 defines the
contract (tokens, merge requests, comments, branch heads, commit statuses,
inbound webhooks); Bitbucket needs a provider that meets it without
changes to the core.

What Bitbucket Cloud offers (read 2026-12-13):

- **REST API 2.0**, described by the OpenAPI document
  ([swagger.json](https://api.bitbucket.org/swagger.json); the rendered
  reference at developer.atlassian.com is built from it):
  - `GET /repositories/{workspace}/{repo_slug}/refs/branches/{name}`, the
    branch with its `target.hash`; 404 for a missing branch.
  - `GET` and `POST /repositories/{workspace}/{repo_slug}/pullrequests`.
    Creating needs `title` and `source.branch.name`; `destination`
    defaults to the main branch. Listing returns open pull requests unless
    `state` says otherwise, and accepts the `q` filtering language.
    Pull request `state` is `OPEN`, `MERGED`, `DECLINED` or `SUPERSEDED`.
    The commit hashes a pull request shows match `[0-9a-f]{7,}`: they may
    be short.
  - `POST …/pullrequests/{pull_request_id}/comments`, a comment with
    `content.raw`.
  - `POST …/commit/{commit}/statuses/build`, a build status: "If the
    specified key already exists, the existing status object will be
    overwritten." Fields `key` and `state` are required; `name`,
    `description`, `url` and `refname` are optional. `state` is one of
    `FAILED`, `INPROGRESS`, `STOPPED`, `SUCCESSFUL`. `url` may hold URI
    template variables that Bitbucket fills in when it shows the link.
  - `GET …/commit/{commit}/statuses`, the build statuses of a commit.
  - Errors are `{"type": "error", "error": {"message": …}}`.
  - The issue tracker endpoints are no longer in the document.
- **Issue tracker removed.** The Bitbucket Cloud
  [changelog](https://developer.atlassian.com/cloud/bitbucket/changelog/)
  entry of 20 August 2026, "Removal of native Bitbucket Cloud Issue
  tracker", says the API endpoints for it "are now fully removed".
- **Webhooks** ([Manage webhooks](https://support.atlassian.com/bitbucket-cloud/docs/manage-webhooks/)):
  a webhook with a secret carries `X-Hub-Signature` as `method=signature`
  (WebSub), the HMAC of the body. Bitbucket uses sha256 for now and says
  that "might change in the future". The page gives a test vector: secret
  `It's a Secret to Everybody`, body `Hello World!`, signature
  `sha256=a4771c39…263c9`. A webhook without a secret is not signed.
- **Event payloads** ([Event payloads](https://support.atlassian.com/bitbucket-cloud/docs/event-payloads/)):
  every delivery has `X-Event-Key` (for example `repo:push`),
  `X-Hook-UUID`, `X-Request-UUID` ("The UUID of the request") and
  `X-Attempt-Number`. Relevant events:
  - `repo:commit_status_created` and `repo:commit_status_updated`, with
    `commit_status` (`name`, `description`, `state` of `INPROGRESS`,
    `SUCCESSFUL` or `FAILED`, `key`, `url`, `type: build`, and
    `links.commit.href`, the commit's API URL ending in its hash) and
    `repository.full_name`. The payload sample has no commit hash field of
    its own.
  - `pullrequest:fulfilled` ("A user merges a pull request"), with
    `pullrequest` (`id`, `state`, `source.branch.name`,
    `merge_commit.hash`).
  - `pullrequest:comment_created` and `issue:*` events are listed too.
  - An actor is a `User`, `Team` or `AppUser`.
- **Credentials.** Repository, project and workspace
  [access tokens](https://support.atlassian.com/bitbucket-cloud/docs/access-tokens/)
  carry scopes chosen at creation, may expire, are not tied to a person
  and cannot sign in to the web UI; project and workspace tokens need a
  Premium plan. [Using access tokens](https://support.atlassian.com/bitbucket-cloud/docs/using-access-tokens/):
  the API takes them as `Authorization: Bearer <token>`, git over HTTPS as
  user `x-token-auth`. No page read says they can be created through the
  API. [App passwords](https://support.atlassian.com/bitbucket-cloud/docs/app-passwords/)
  now leads to the API tokens page, which calls API tokens "the long term
  replacement for App passwords"; API tokens belong to a person.

## Decision

Add a builtin `bitbucket` SCM provider (`plugins/scm-bitbucket`) for
Bitbucket Cloud, importing only `pkg/`, built like `github`: a small
hand-written client, a fake API (`bitbuckettest`), and secrets named in
the configuration and read through the host (ADR 0038).

**Configuration:** `{apiURL, tokenEnv, webhookSecretEnv, ciKeys, timeout}`.

- `apiURL` defaults to `https://api.bitbucket.org/2.0`; tests point it at
  the fake.
- `tokenEnv` (default `BITBUCKET_TOKEN`) holds a repository, project or
  workspace access token with the scopes `repository:write` and
  `pullrequest:write`. `webhookSecretEnv` (default
  `BITBUCKET_WEBHOOK_SECRET`); unset, inbound webhooks answer
  `ErrNotSupported` (404), as for the other providers.

**Credentials:** access tokens only, sent to the API as a bearer token
and to git as the password of user `x-token-auth` (`scm.Token.GitUser`).
App passwords are being retired and API tokens are a person's credential,
so neither is supported. `IssueToken` hands the configured token to the runner, like
GitLab's `service` mode: Bitbucket has no documented API to mint a
narrower one. `Info().BranchScopedTokens` is false; protect the main
branch with branch restrictions.

**Repositories:** `RepoPath` reads `workspace/slug` from
`https://bitbucket.org/ws/slug(.git)`, `https://user@bitbucket.org/…`,
`git@bitbucket.org:ws/slug.git` or `ws/slug`.

**Operations:**

- `GetBranchHead` reads `target.hash`. Bitbucket answers 404 for a missing
  repository too, so on a 404 the provider reads the repository: if that
  fails, the error is returned as is, otherwise `ErrBranchNotFound`.
- `OpenMergeRequest` opens a pull request from the source to the target
  branch. Bitbucket has no idempotency keys: the key is kept in the
  description as the same hidden marker the other providers use, and open
  pull requests of the same branches (`q=source.branch.name = "…" AND
  destination.branch.name = "…"`, quotes and backslashes escaped) are
  searched first. `MR.ID` is the pull request id. `MR.SourceSHA` is the
  branch head the provider read first, because the pull request shows a
  short hash.
- `CommentMergeRequest` posts a pull request comment; 404 is `ErrNotFound`.
- `SetCommitStatus` (ADR 0060) posts a build status with `key` and `name`
  set to the status name, `SUCCESSFUL` or `FAILED`, the title as
  `description`, the link as `url` and the branch as `refname`. A repeat
  overwrites the status of the same key. The summary does not fit and is
  not sent. 404 is `ErrNotFound`.

**Inbound webhooks** (`/hooks/bitbucket/<project>`):

- `X-Hub-Signature` must be `sha256=` and the hex HMAC-SHA256 of the raw
  body under the secret, compared in constant time. Any other method is
  refused rather than trusted: if Bitbucket changes it, deliveries fail
  visibly (401) until the provider follows.
- `X-Request-UUID` is the delivery id the server deduplicates on.
- `repo:commit_status_created` and `repo:commit_status_updated` decide the
  commit's CI the way GitHub Actions runs do (ADR 0035):
  - `FAILED` or `STOPPED` → `ci.pipeline.failed` at once;
  - `SUCCESSFUL` → the provider lists the commit's build statuses, and
    maps to `ci.pipeline.succeeded` only when every other counted status
    is `SUCCESSFUL` (the event's own key is taken from the event, which
    is newer than the listing); otherwise the event is ignored;
  - `INPROGRESS` and unknown states are ignored;
  - counted statuses are every key except `bloomery/evidence`, Bloomery's
    own status (ADR 0060), or only the keys in `ciKeys` when set;
  - the commit hash is the last segment of `links.commit.href`; the
    branch is the status's `refname` (empty when the CI sets none, and
    then the signal goes to every running run of the project, as for any
    provider);
  - payload `{ref, sha, pipelineId, status, name, url}`, GitLab's keys
    plus GitHub's extras; `pipelineId` is the build status key, since a
    build status has no numeric id.
- `pullrequest:fulfilled` with `state: MERGED` → `scm.mr.merged` with
  `{mergeRequest, sha}`. `sha` is the merge commit's hash as Bitbucket
  shows it, which may be short.
- Every other event is verified and ignored (202).

**Not supported** (`ErrNotSupported`, or ignored for webhooks):

- `CommentIssue`: Bitbucket Cloud has no issue tracker any more.
- Issue triggers (ADR 0029, ADR 0056): the `issue:*` events still listed
  on the payloads page cannot fire without the tracker. Pull request
  comments are not mapped to issue events either: unlike GitHub, Bitbucket
  numbers pull requests apart from issues, and the server answers an issue
  event through `CommentIssue`. Teams on Bitbucket start runs from Jira
  (ADR 0039).
- Branch-scoped tokens and tokens per lease: see Credentials.
- Bitbucket Data Center (Server): another API (`/rest/api/1.0`) and
  another provider if it is wanted.

## Consequences

- Projects can use `repo: {provider: bitbucket, url:
  https://bitbucket.org/ws/repo}`; `Project.spec.repo.provider` accepts
  `bitbucket`. Each repository gets a webhook to
  `/hooks/bitbucket/<project>` with a secret, for **Build status
  created**, **Build status updated** and pull request **Merged**.
- The runner used to send every SCM token to git as HTTP Basic with the
  fixed user name `oauth2`. Atlassian documents `x-token-auth` as the user
  name for access tokens over HTTPS ([Using access
  tokens](https://support.atlassian.com/bitbucket-cloud/docs/using-access-tokens/):
  `git clone https://x-token-auth:{repository_access_token}@bitbucket.org/…`).
  So the provider names it: `scm.Token` gains `GitUser` (empty means
  `scm.DefaultGitUser`, `oauth2`, what GitLab and GitHub accept), the
  plugin protocol carries it as `SCMToken.git_user`, the lease as
  `Credentials.scm_token_user`, and the runner sends that user name. A
  plugin or server from before this change sends none, and the runner
  keeps using `oauth2`. The SCM conformance suite checks the user name
  each builtin's tokens carry, in process and over gRPC.
- Tests use the in-memory API (`bitbuckettest`), which overwrites statuses
  by key and shows pull request hashes shortened, as Bitbucket does. The
  SCM conformance suite runs against it in process and over gRPC; an
  integration test drives `/hooks/bitbucket/<project>` to a finished run.
  `TestRealBitbucket` makes read-only calls when `BITBUCKET_TOKEN` and
  `BITBUCKET_TEST_REPO` are set. Mutation checks on the signature check,
  the event mapping and both state mappings are all caught by the tests.
- Bitbucket fills URI templates in a status `url`; Bloomery's links have
  no braces, so nothing is escaped.
- The listing reads one page of 100 statuses, like the GitHub provider's
  workflow runs.

## Alternatives considered

- **Pipelines events instead of build statuses.** Bitbucket Pipelines'
  only webhook is an OpenTelemetry trace (`pipeline:span_created`), and
  Pipelines reports build statuses anyway, as do Jenkins, Bamboo and
  other CI that reports to Bitbucket. Build statuses cover all of them.
- **Map each build status on its own, like GitLab pipelines.** A commit
  with two CI keys would then succeed on the first one to pass. Taking
  them together is the rule GitHub already follows (ADR 0035).
- **App passwords or API tokens with Basic auth.** App passwords are being
  retired; API tokens belong to a person, which the GitHub ADR (0028)
  already steers away from.
- **Look the commit up by the status's self link, or by the pull
  request.** `links.commit.href` already ends in the full hash.
