-- Gateway usage settles after the task (ADR 0066): when to read a
-- completed task's gateway spend again, NULL once settled or when the
-- gateway's figure is final at completion.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE tasks ADD COLUMN usage_settles_at timestamptz;

CREATE INDEX tasks_usage_settles_at ON tasks (usage_settles_at) WHERE usage_settles_at IS NOT NULL;
