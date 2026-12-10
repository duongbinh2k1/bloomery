# Backlog

Deferred work and known gaps. Every TODO in the code points to an entry here
or to an issue.

| Item | Origin | Notes |
|---|---|---|
| Policy `spec.rules[]` (CEL conditions) | DESIGN §10.3, M1 | Not parsed yet; the schema has no `rules` field. |
| `bloomery apply --prune` | DESIGN §6.2, M1 | Needs a label or file-set marker to know what a prune may delete. |
| Idempotency-Key table for state-changing RPCs | CLAUDE.md, M1 | Apply/Delete are naturally idempotent; StartRun (M2) needs the table. |
| Deleting a Pack still used by a project | M1 | Allowed today; the project's chain then skips the pack. Reject or warn. |
| Signed audit checkpoints, no UPDATE/DELETE grant on `audit_log` | DESIGN §20 | M5 with roles and keys. |
| Escaping a literal `${{` in templates | ADR 0005 | No escape syntax yet. |
| Artifact types in `produces` checked against packs | DESIGN §17.3 | Workflow admission does not check `produces` yet. |
