# 0058 — Holdout checks agents never see

- Status: Accepted
- Date: 2026-12-12
- Builds on: ADR 0050 (check rules), ADR 0051 (fresh-sandbox verify)

## Context

An agent sees every test in its workspace and is told to make them pass.
Protected paths (ADR 0040) and read-only check rules (ADR 0050) stop it
from editing the checks, but not from fitting the code to them: special-
casing the inputs a test uses, or returning what an assertion expects.
Models trained on rewards have been observed to go further and tamper
with the checks themselves ([Denison et al., 2024](https://arxiv.org/abs/2406.10162)).
Machine learning answers the same problem with a
[test set](https://en.wikipedia.org/wiki/Training,_validation,_and_test_data_sets)
the model never trains on. A QA team wants the same: checks it owns,
which the agent cannot read, run on what the agent delivered.

## Decision

1. **Pack field.** `Pack.spec.holdout: {digest, run}` pins a bundle
   (tests, scripts, data) and the shell command that runs it. The bundle
   is pushed with `bloomery holdout push <dir>` and kept with check rules
   (same store, same canonical tar, same secret scan, same
   `PushCheckRules` RPC); admission rejects a digest the server does not
   hold or an empty command. A QA team owns the holdout by owning a pack
   that projects adopt; changing it is a Pack revision.
2. **Frozen per run.** The run snapshot records `holdouts`: pack →
   `{digest, run}`. The JobSpec of an **agent** task lists them in
   `verify.holdouts: [{pack, digest, run}]`, sorted by pack, so the
   JobSpec digest in the attestation names them. Integrate tasks do not
   get them: a holdout checks what an agent delivered.
3. **Only after the agent.** The runner fetches a holdout bundle only
   once the agent's sandbox is destroyed, at the fresh-sandbox step of
   ADR 0051, which a holdout turns on by itself: a work tree of the
   task's commit, a new sandbox without the MCP gateway, setup and the
   data plan again. That sandbox mounts the bundles read-only at
   `/bloomery/holdout/<pack>`; no sandbox an agent works in mounts them
   (a test checks both). `FetchCheckRules` serves a holdout digest only
   to the leaseholder of a task whose JobSpec names it.
4. **Order.** With `verify.freshSandbox`, the project's checks run first;
   a failure there fails the task with `verify_failed` and the holdouts do
   not run. Then each pack's `run` command, with `$BLOOMERY_HOLDOUT` set to
   its directory, in the commit's work tree.
5. **Nothing to learn from.** The command's output is discarded: not in
   the task log, the verify report or the attestation. The task log says
   `holdout checks of pack <p>: passed|failed`; the attestation records
   `holdouts: [{pack, digest, passed, durationMs}]`. A failure fails the
   task with `holdout_failed` and nothing is pushed; there is no fix
   round, since telling the agent what failed would hand it the test. The
   pack's owners run the holdout on the commit themselves to see why.
6. **Sandbox.** Like check rules, a holdout needs a sandbox that enforces
   read-only mounts; the process sandbox refuses, and the task fails with
   `sandbox_failed`.

## Alternatives

- **Holdouts in the repository, protected.** The agent could still read
  them and fit the code to them; protection only stops edits.
- **A fix round with the failure.** The agent would learn the hidden test
  from its failure message, which defeats the holdout. A summary that
  names no input could come later, if teams ask for it.
- **A separate workflow node run by QA.** Possible today with a `script`
  node, but its files would sit in the repository or the run branch, and
  the check would not be tied to each agent task's commit and
  attestation.

## Consequences

- An agent task with a holdout always pays for a second sandbox, setup
  and data plan, as with `verify.freshSandbox`.
- A holdout that depends on the commit's layout (paths, package names)
  must be kept in step with the code by its owners.
- Counts of tests inside a holdout are not recorded: only the command's
  exit status. A holdout that wants finer evidence can be split across
  packs.
- Not done: holdouts on integrate tasks' merged commit, and a review that
  lets a person see the output of a failed holdout in the UI without it
  reaching the agent.
