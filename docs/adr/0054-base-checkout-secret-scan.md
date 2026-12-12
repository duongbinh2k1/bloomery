# 0054 — Secret scan of the checkout before an agent starts

- Status: Accepted
- Date: 2026-12-12
- Extends: ADR 0032

## Context

ADR 0032 scans the files a task changed, after the agent, before the
push. A secret already committed to the repository is never looked at:
the agent reads it, sends it to its model provider with the rest of its
context, and can use it from the sandbox. Egress is closed by default,
but hosts on the allowlist (the SCM, a package registry) are exactly the
ones such tokens open. Hard-coded secrets in repositories are common:
GitGuardian's [State of Secrets Sprawl 2025](https://www.gitguardian.com/state-of-secrets-sprawl-report-2025)
reports that 70% of the secrets leaked in public repositories in 2022
were still valid when it was written. GitHub's [secret scanning](https://docs.github.com/en/code-security/concepts/secret-security/secret-scanning)
scans a repository's whole contents for the same reason.

## Decision

- Before an **agent** task's sandbox is created, the runner scans the
  files git tracks in the checkout the task starts from, with the same
  scanner and rules as ADR 0032 ([Betterleaks](https://github.com/betterleaks/betterleaks),
  inline allow comments ignored, no provider validation) and the same
  skips: `Project.spec.verify.secretAllow` and files over 1 MiB or binary.
  Script and integrate tasks are not scanned: no model reads their files.
- New policy field `scan.onBaseSecret`, ordered `off < warn < fail`;
  unset means `warn`. The engine copies it into the JobSpec's `scan`
  section.
  - `warn`: the task log names the findings as `path:line (rule)` and the
    agent runs.
  - `fail`: the task fails with `base_secret_detected` before the agent
    starts; the error names the findings the same way.
  - `off`: no scan.
- The task attestation records `baseSecretScan: {commit, result, findings}`
  with `result` `passed`, `warned` or `failed`. It never holds a secret.
- The runner remembers results in memory by base commit and allow list
  (at most 256), so the stories of a foreach, which share a base commit,
  scan it once. A restart or an upgrade, which may bring new rules,
  starts afresh. Files are scanned in batches of up to 32 MiB of content,
  so a large repository is not held in memory.

## Consequences

- A repository with a committed secret is visible in every agent task's
  log and attestation from now on; `fail` lets an organization keep
  agents away from it until the secret is removed and rotated.
- Removing a secret from the tip does not remove it from history; the
  agent sees only the checkout, so the scan does too.
- The first task on a new commit pays for a scan of the whole checkout.
  Betterleaks scans quickly, but a very large repository adds seconds.
- Not done: hiding the files from the agent instead of failing, and
  scanning knowledge passages and MCP results the agent receives.
