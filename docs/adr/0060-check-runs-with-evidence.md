# 0060 — The evidence status on merge request commits

- Status: Accepted
- Date: 2026-12-12

## Context

Once a run's attestation exists the server comments the verification
result on each merge request the run opened (DESIGN §18.2,
`runs.MRCommenter`). A comment scrolls away and cannot be required by
branch protection. Reviewers look at the checks next to the merge button,
and the BACKLOG asked for the run's evidence there: a GitHub check run or
a GitLab commit status that links to the run in the Bloomery UI.

What the SCMs offer (read 2026-12-12):

- GitHub check runs, `POST /repos/{owner}/{repo}/check-runs`
  ([docs](https://docs.github.com/en/rest/checks/runs)): a name, the head
  SHA, a conclusion (`success`, `failure`, …), a details URL, an external
  id and an output with a title and a Markdown summary of at most 65535
  characters. "Write permission for the REST API to interact with checks
  is only available to GitHub Apps": a token cannot create them. A check
  run is updated with `PATCH …/check-runs/{id}`, and listed per commit
  with `check_name`, `app_id` and `filter=latest`.
- GitHub commit statuses, `POST /repos/{owner}/{repo}/statuses/{sha}`
  ([docs](https://docs.github.com/en/rest/commits/statuses)): `state`
  (`error`, `failure`, `pending`, `success`), `target_url`, `description`,
  `context`. Anyone with push access may create them; GitHub keeps every
  status, at most 1000 per SHA and context, and the combined status reads
  the latest of each context.
- GitLab, `POST /projects/:id/statuses/:sha`
  ([docs](https://docs.gitlab.com/api/commits/#set-commit-pipeline-status)):
  `state` (`pending`, `running`, `success`, `failed`, `canceled`,
  `skipped`), `ref`, `name`, `target_url` and `description` (each at most
  255 characters). The status is a job in an `external` stage; existing
  pipelines of the commit are searched first, and "if no suitable
  pipeline exists, a new pipeline is created". A concurrent update
  answers 409, to be retried. GitLab's
  [service](https://gitlab.com/gitlab-org/gitlab/-/blob/master/app/services/ci/create_commit_status_service.rb)
  only updates a job of that name while it is pending or running; a
  finished one is followed by a new job.

## Decision

### One interface method

`scm.Provider` gains `SetCommitStatus(ctx, repo, scm.CommitStatus)`
(DESIGN §18.2, §23). `CommitStatus` holds the SHA, the branch (`Ref`), a
name, a state, a one-line title (at most 140 characters), a Markdown
summary, a details URL and an external id; `Validate` checks them before
any call. Setting the same name on the same SHA again replaces what the
SCM shows, so a repeat is safe. A method rather than an optional
interface, like `CommentIssue` (ADR 0029): every builtin implements it,
and the gRPC adapter needs one RPC either way. A provider without
statuses answers `ErrNotSupported`; a plugin built before this ADR has no
`SetCommitStatus` RPC, and the adapter reads its plain `Unimplemented` as
`ErrNotSupported`. An unknown commit is `ErrNotFound`.

- `github` with an App writes a check run: conclusion = state, output
  title and summary, details URL, external id. It first lists its own
  latest check runs of that name on the commit (`app_id`, `check_name`)
  and updates the one with the same external id, so a repeat does not add
  a second check run. The installation token gains `checks: write`;
  existing installations must accept the new permission on GitHub.
- `github` with a token writes a commit status (context = name,
  description = title, target URL = link): the only option GitHub gives a
  token. It needs `repo:status` (classic) or the "Commit statuses" write
  permission (fine-grained). The summary has no place there.
- `gitlab` writes the external job (description = title, target URL =
  link, `ref` = the merge request's source branch, as the docs advise for
  a commit in a merge request). The summary has no place there either.
- `local` records the status in the repository's git directory, the
  latest per name, so the demo and the e2e tests can read it.

### What is posted, and when

Once, with the final result, when the run attestation exists: the same
moment as the verification comment. The status reports evidence, and
there is none to verify before the run has ended; a pending status at
merge request time would add a second write per merge request and a
state that, for a run waiting on people, may stay pending for days.

- Commit: the SHA the merge request was opened at (`merge_requests.
  source_sha`), the commit the evidence covers. A later push to the
  branch is not covered, and its head carries no evidence status.
- Name: `bloomery/evidence` (`scm.EvidenceStatusName`) everywhere, so a
  branch protection rule can require it whatever the credentials.
- State: `success` when the run succeeded and its evidence verifies with
  the server's keys, otherwise `failure` (a failed or canceled run, or
  evidence that does not verify). No `neutral`: a run that did not succeed
  should not look mergeable.
- Title: `Evidence verified; run succeeded`, `Evidence did not verify;
  run failed`, and so on.
- Summary: the verification comment (verdict, attestation counts by
  kind, verification errors, the offline `bloomery evidence verify`
  command), cut to 65535 characters. It carries no prompt, file content
  or secret: verification errors name attestations and checks, not data.
- Link: `<publicURL>/runs/<run id>?tab=evidence`, which opens the
  Evidence tab (the run page now keeps its tab in the URL). Without
  `publicURL`, or when the link would pass 255 characters, the status is
  set without one.
- External id: the run id.

### Its own retries, beside the comment

`runs.MRChecker` runs on every replica like `MRCommenter` and claims one
merge request at a time (`FOR UPDATE SKIP LOCKED`) whose run attestation
exists and whose status is not reported. It does not share the
commenter's transaction: a status the SCM refuses (an App that has not
accepted `checks: write`, a token without the status scope) must neither
block nor repeat the comment. Migration 0028 adds `check_reported_at`,
`check_attempts` and `check_retry_at` to `merge_requests`; merge requests
already commented when the server is upgraded are marked reported, so no
status is set on old merge requests.

- Success: `check_reported_at` is set with audit `mr.check` and event
  `dev.bloomery.mr.check_reported` (`runId`, `mergeRequest`, `url`, `sha`,
  `state`) in the same transaction.
- `ErrNotSupported`: marked reported, nothing recorded: nothing happened.
- Any other error: `check_retry_at` moves 10s, 20s, 40s … up to an hour
  ahead and the next merge request goes first. After 12 failed attempts
  (about three and a half hours), or at once for `ErrNotFound`, the
  server gives up: audit `mr.check.abandoned` and event
  `dev.bloomery.mr.check_abandoned` with `reason` (`attempts` or
  `notFound`) and `attempts`. The error itself is logged, not stored: a
  plugin's error text is not checked for what it contains.
- A crash between the call and the commit sets the same status again,
  which replaces it (at least once, harmless).

### Not CI

A workflow waits for CI through `ci.pipeline.*` signals, and Bloomery's
own status must never become one.

- GitHub: an App's check runs form a check suite of that App, which
  `check_suite` mapping ignores unless `ciApp` names it; `ciApp` must not
  name Bloomery's own App. Commit statuses send `status` events, which the
  provider ignores.
- GitLab: when the commit has no pipeline, GitLab creates an external
  pipeline holding only `bloomery/evidence`, and its Pipeline Hook would
  look like CI success or failure. The provider ignores a pipeline whose
  `builds` are all named `bloomery/evidence`. When the status joins a CI
  pipeline, a `failure` makes that pipeline failed, which is the point
  for "pipelines must succeed"; the run has ended by then, so the signal
  reaches no waiting run.

## Consequences

- Reviewers see `bloomery/evidence` next to CI and it links to the run's
  evidence. GitHub can require it by name in a ruleset, which also holds
  back a later push that no run covers. GitLab cannot require a job by
  name: "Pipelines must succeed" blocks a failed status, not a missing
  one.
- GitHub App installations must grant `checks: write`; until they do,
  the status fails, is retried and abandoned, and the comment is
  unaffected.
- One more server loop and one more method for SCM plugins; out-of-tree
  plugins keep working and report no status.
- GitLab's answer to an unknown commit with a `ref` is not documented;
  the provider maps 404 to `ErrNotFound`, and any other answer is
  retried and then abandoned.

## Alternatives

- **Post from `MRCommenter` in the same transaction.** One loop, but a
  refused status would roll back and repeat the comment on every poll.
- **A pending status when the merge request opens.** Two writes per merge
  request and a status that may stay pending for days; the absence of a
  status already says "not yet".
- **Commit statuses on GitHub in App mode too.** One code path, but no
  summary, and check runs are what GitHub shows best; Apps can write
  them.
- **Only the run page as link.** The evidence tab is what a reviewer
  wants; keeping the tab in the URL is a small change to the UI.
