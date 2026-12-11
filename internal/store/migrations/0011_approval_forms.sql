-- Form input on human nodes (DESIGN §8.2, §11.3): the values a person
-- submitted with their approval, validated against the node's JSON Schema.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE approvals ADD COLUMN form jsonb;
