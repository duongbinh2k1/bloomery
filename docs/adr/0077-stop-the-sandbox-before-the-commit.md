# 0077 — Stop the agent's sandbox before checking and committing its work

- Status: Accepted
- Date: 2026-12-14

## Context

The runner checks an agent task's work tree outside the sandbox and then
commits it: secret scan (ADR 0032), protected paths (ADR 0013, 0040), the
checks the commit's attestation reports (ADR 0013). Until now the agent's
sandbox stayed up until the end of the task, after the push. A process the
agent started in the background (`cmd &`, `nohup`, `setsid`, a double fork)
kept running in it, and the work tree is mounted read-write. A write that
landed after the checks and before `git commit` went into the commit
unchecked: past the secret scan, past protected-path review, and different
from what the verify report says passed. The attestation signs that commit.

The same held for an agent resolving a merge conflict in an integrate task
(ADR 0047): the box stayed up while the runner looked for conflict markers,
protected paths and secrets, and was reused for the next merge and the
checks.

Within the agent's rounds there is a second, smaller window: the checks run
on the tree as it was when they started, and the tree is put back to it
afterwards (`observeChecks`), but a write between the end of the checks and
the end of the task changed the tree the checks vouched for.

The question came from a reader of the project's write-up: is work a
backgrounded child does after the step ends covered by the receipt?

## Decision

- The agent's sandbox is destroyed as soon as the agent's work (rounds,
  checks, reading outputs and lessons) is over, before anything checks the
  work tree. Only then do the MCP pin report, the secret scan, the
  protected-path check and the commit run. A sandbox that cannot be
  destroyed fails the task with `sandbox_failed`: nothing is checked,
  committed or pushed.
- When checks ran, the runner records the tree they ran on (the tree
  `git write-tree` gives for the work tree, as staged for a commit) and,
  after the sandbox is gone, puts the work tree back to it, saying which
  files changed after the checks. The commit is the tree that was checked.
- The protected-path check runs once more on the final tree, in `fail` mode
  too (under `review` it already did), since the check after the last round
  raced with anything still running.
- An integrate task closes its box after the agent resolves a conflict and
  before checking the resolution; a later conflict or the merged commit's
  checks get a new box, with the agent prepared again.
- `sandbox.Sandbox.Destroy` gains a contract: at `IsolationContainer` and
  above it stops every process the sandbox's commands started, detached ones
  included, before it returns, so nothing writes to a mounted directory
  afterwards. The conformance suite checks it with a backgrounded and a
  `setsid` writer. The docker provider meets it (`docker rm -f` kills the
  container's PID namespace before it returns).

## Consequences

- A commit, its verify report, its secret scan and its protected-path result
  describe the same tree. A background writer can no longer slip content
  past them.
- An honest agent that leaves a watcher or dev server running loses nothing
  but what that process wrote after the checks, and the task log says so.
- The `process` provider makes no such promise: a command it ran has
  returned, so its process group is no longer tracked, and `setsid` escapes
  a process group anyway. It is not a security boundary in any case (no
  filesystem, user or network isolation; DESIGN §13.2), so policy
  `sandbox.minIsolation: container` is what keeps agents off it.
- Freshly verifying a commit (ADR 0051) no longer needs its own destroy: the
  agent's sandbox is already gone.
- Resolving several conflicts in one integrate task now costs one sandbox
  per conflict; conflicts are rare.

## Alternatives considered

- **Compare the tree before and after the checks and fail on a difference.**
  Fails honest agents that leave a watcher running, and still needs the
  sandbox stopped to know the tree no longer moves.
- **Freeze the work tree (pause the container) instead of destroying it.**
  `Pause` is optional (not every provider has it) and a paused process
  writes again if anything resumes it; nothing after this point needs the
  sandbox.
- **Scan and check git objects instead of the work tree.** Closes the race
  for the scan but not for the protected-path check or the verify report,
  and is a larger change than stopping the writer.
