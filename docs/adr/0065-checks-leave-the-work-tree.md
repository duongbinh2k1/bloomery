# 0065 — Checks leave the agent's work tree as they found it

- Status: Accepted
- Date: 2026-12-13
- Builds on: ADR 0013 (self-fix loop), ADR 0051 (fresh sandbox)

## Context

The runner runs the project's checks in the agent's sandbox, in the same
work tree it then commits (DESIGN §17.1). Checks write files there:
Python bytecode (`__pycache__/*.pyc`), coverage data, build output, files
a test rewrites. `git add --all` then commits them with the agent's work.

A real run with DeepSeek through podman (`examples/real-run`) showed it:
the reviewer asked the agent to drop the committed `__pycache__/`
directories, the agent added a `.gitignore`, and the next commit still
carried changed `.pyc` files, because a file git already tracks stays
tracked whatever `.gitignore` says, and the agent has no git to untrack
it. Neither the agent nor the reviewer can fix what the runner adds after
the agent stops.

A fresh sandbox (ADR 0051) checks only committed files, so it does not
help: the files are already in the commit.

## Decision

Checks observe the work tree; they do not change what is committed.

1. Before the checks of each round, the runner records the tree the work
   tree would commit (`git add --all` into a scratch index, starting from
   `HEAD`, then `write-tree`); the task's own index is not touched.
2. After the checks, it compares the work tree with that tree and puts it
   back: files the checks added are removed, files they changed or removed
   come back from the recorded tree (`git restore --worktree`). Removal goes
   through an `os.Root` on the work tree, since the sandbox is still running
   and could swap a directory for a symlink.
3. The task log names what was put back ("the checks changed N file(s),
   put back so they stay out of the commit: …").
4. Files `.gitignore` excludes and git does not track are left alone: they
   are never committed, and keeping them lets a fix round reuse caches.
5. A failure to record or restore fails the task with `workspace_failed`.

This holds for the checks of agent tasks and of an integrate task's
conflict-resolving agent. Script tasks have no checks; an integrate task's
checks on the merged commit run after the commit is made.

## Consequences

- A commit holds what the agent wrote, whatever the checks write.
- A fix round starts from the agent's work, not from check output.
- A check that generates code the commit needs (for example
  `go generate` as a check) no longer works: generating is the agent's
  job or a script task's, and a check that wants it checked compares
  instead of writing.
- The cost is two `git add` passes over the work tree per round.
