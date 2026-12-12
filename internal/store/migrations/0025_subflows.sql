-- Subflows (ADR 0044): the node that started a child run, and what a run
-- returns. Migrations are forward-only.

-- +goose Up
ALTER TABLE runs ADD COLUMN parent_node_id uuid REFERENCES node_instances (id);
ALTER TABLE runs ADD COLUMN outputs jsonb;
CREATE INDEX runs_parent_idx ON runs (parent_run_id) WHERE parent_run_id IS NOT NULL;

-- +goose Down
DROP INDEX runs_parent_idx;
ALTER TABLE runs DROP COLUMN outputs;
ALTER TABLE runs DROP COLUMN parent_node_id;
