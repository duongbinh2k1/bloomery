-- AI inventory report (ADR 0049): task attestations by type and time.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE INDEX attestations_type_time_idx ON attestations (predicate_type, created_at);
