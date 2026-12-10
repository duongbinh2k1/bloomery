# 0005 — CEL for all expressions

- Status: Accepted
- Date: 2026-12-10

## Context
Workflows need conditions (gates, wait matches), computed values (foreach
items, action arguments) and string templates (prompts). Policy rules will
need conditions too. Expressions come from YAML written by users, so they
must be safe to evaluate on the server, cheap to check at admission, and
evaluable inside the engine's pure `Reconcile`.

## Decision
Use CEL (`cel.dev/cel-go`) for every expression; template strings embed CEL
as `${{ <cel> }}` (`internal/expr`).
- One environment per context: node fields (`inputs`, `run`, `nodes`,
  `feedback`, `now()`, `artifact()`), plus `item`/`index` in foreach templates
  and `signal` in wait matches. Using a variable outside its context fails
  type-checking at admission.
- Expressions are parsed and type-checked at admission; gate conditions must
  be `bool` (or `dyn`). Source is capped at 4 KiB and each evaluation at
  100 000 CEL cost units.
- `now()` and `artifact(name)` are macros over values passed into the
  evaluation (`Vars.Now`, `Vars.Artifacts`), not functions with side effects,
  so evaluation stays pure.
- Prefer CEL's built-in operators over custom functions. Two design examples
  were changed to valid CEL: `has(feedback)` → `feedback != ""` (CEL's `has()`
  only accepts field selections; `feedback` is always declared, `""` when
  absent), and `nodes['x'].artifacts.exists('spec')` → `'spec' in
  nodes['x'].artifacts` (a member `exists(name)` overload collides with
  CEL's `exists(x, pred)` macro).
- `${{` opens an expression; the closing `}}` is found outside string
  literals and nested braces, so `${{ {'a': {'b': 1}}.a }}` works.

## Consequences
- Non-Turing-complete, sandboxed, with cost limits: safe for user input.
- The same language serves workflows and, later, policy `rules[]`.
- Users must learn CEL's idioms (`in`, `has()` on fields only).
- There is no escape for a literal `${{` in templates yet.

## Alternatives considered
- Go templates / Jinja-like engines: Turing-complete, harder to bound, no type checking.
- JavaScript (goja) or Starlark: far more power than needed and harder to sandbox and cost-bound.
- Expr (expr-lang): capable, but CEL is a cross-language standard also used by Kubernetes and Envoy.
