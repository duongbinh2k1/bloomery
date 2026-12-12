-- Runner labels a task requires (ADR 0042). Migrations are forward-only.

-- +goose Up
ALTER TABLE tasks ADD COLUMN req_labels text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE tasks DROP COLUMN req_labels;
