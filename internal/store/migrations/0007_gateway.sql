-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- The gateway's id of the virtual key issued for the task's current lease
-- (DESIGN §16). Never the key itself.
ALTER TABLE tasks ADD COLUMN gateway_key_id text;
