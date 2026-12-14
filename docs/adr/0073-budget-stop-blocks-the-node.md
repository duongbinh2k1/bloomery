# 0073 — A task the gateway stops for budget blocks its node

- Status: Accepted
- Date: 2026-12-13
- Amends: ADR 0019 (budget, model gateway), ADR 0066 (usage settles later)

## Context

DESIGN §16.2 promises that a node out of budget goes to
`blocked(budget)`, a project owner raises the ceiling, and the node runs
again. The engine kept that promise only between tasks: before enqueuing
a task it compares the node's recorded spend with its ceilings. Within a
task, the gateway's key cap (`max_budget`) stops the agent, and the task
fails. The reconciler then failed the node and the run, so the owner had
nothing to raise.

A real run showed it (`examples/real-run/starters`, 2026-12-13: the
starter pack's `upgrade-deps` on `ledger`, a node ceiling of $0.004
behind LiteLLM on DeepSeek). Claude Code's first call cost about $0.007,
LiteLLM refused the second with HTTP 422 and error type
`budget_exceeded`, and Claude Code 2.1 exited 1 four seconds in, with
that error as its JSON result:

```
API Error: 422 {"type":"error","error":{"type":"invalid_request_error",
"message":"Budget has been exceeded! Key=… Current cost: 0.0071…,
Max budget: 0.004","litellm_error_type":"budget_exceeded"}}
```

The task failed with `harness exited with 1`, and the run failed. The
recorded cost was $0.00: LiteLLM's usage settles after the task (ADR
0066), so checking the recorded spend against the ceiling at failure
would have missed it.

A second problem waited behind the first. Every task of a node was
attempt 1 with idempotency key `<run>/<node>/1`, and enqueuing a task
whose key exists does nothing (that is what makes Apply idempotent). A
node that came back `ready` after a failed task would never get a new
one.

## Decision

1. **The harness reports a budget stop.** `harness.RunResult` gets
   `BudgetExceeded`, set on a failed run that stopped because the model
   gateway refused a call with the task's budget spent.
   `harness.BudgetRefusal(text)` recognises the refusal (LiteLLM's error
   type `budget_exceeded` or its message "Budget has been exceeded").
   The `claude-code` harness reads it from the CLI's JSON result. The
   plugin protocol carries it (`HarnessResult.budget_exceeded`, field 8).
   The `cli` harness does not report it yet (BACKLOG).
2. **The runner fails such a task with code `budget_exceeded`**, the
   engine's `ErrCodeBudget`, instead of `harness_failed`.
3. **The reconciler blocks the node instead of failing it.** When an
   agent task fails, a ceiling applies, and either the task's code is
   `budget_exceeded` or the recorded spend already reaches a ceiling,
   the node goes to `blocked(budget)` and `budget.exceeded` is emitted,
   with `gatewayRefused: true` for a refusal. The refusal counts even
   when the recorded spend is below the ceiling, because that figure is
   provisional. Script tasks, and agent tasks without a ceiling, fail as
   before.
4. **A raise gives the node a new attempt.** A node that becomes `ready`
   with an earlier task gets attempt = the latest attempt + 1 and
   idempotency key `<run>/<node>/<attempt>`. Attempt 1 keeps the key it
   always had. The new attempt starts from the run branch; a failed
   attempt pushes nothing.

## Consequences

- "Hit the ceiling, raise it, carry on" works with a real model: the
  same run as above blocked at $0.004, the owner raised the node to
  $0.30, and attempt 2 finished the upgrade (`examples/real-run/README.md`,
  "The starter pack").
- The agent's work in the stopped attempt is lost, which is the cost of
  a clean restart. The session cannot be resumed in a new task.
- Until usage settles, the raised attempt's key is capped at the raised
  ceiling minus the provisional spend, so it may spend slightly more
  than the ceiling allows. The settler corrects the recorded figures
  (ADR 0066).
- Recognising the refusal from CLI output depends on the gateway's
  wording. A gateway that words it differently produces an ordinary
  failed task, as before this ADR.
- The property test now also gives agent tasks costs and budget
  refusals, has the owner raise ceilings, and checks that idempotency
  keys are never reused.

## Update (2026-12-14): every harness but Aider

- `codex` reads the refusal from the failed turn's message, `opencode` from
  its error events, and `cli` from the events the profile marks as failures
  and from the last 16 KiB of the CLI's stderr (`harnesskit.Stderr`, which
  the other two read as well). Checked with the real CLIs against a LiteLLM
  key capped at $0, which the gateway refuses before calling a model
  (Codex 0.177.4, OpenCode 1.19.6, and the `codex`, `gemini` and `opencode`
  profiles; LiteLLM answers HTTP 422 with type `budget_exceeded`). The
  `realagent` tests `*BudgetRefusal` repeat the check with
  `BLOOMERY_CLI_SPENT_KEY`.
- Aider 0.86.2 exits 0 on the refusal and prints a traceback without the
  gateway's message, so its runs cannot be told apart; the node's checks
  or `produces` catch a run that did nothing.
- Considered and not done: having the runner skip a fix round when the
  harness's own cost figure says the budget is spent. That figure is the
  CLI's estimate (Claude Code prices a DeepSeek model as a Claude one), so
  it would block nodes that still have budget. The gateway's cap is the
  limit, and a refused round now blocks the node in every harness above.
