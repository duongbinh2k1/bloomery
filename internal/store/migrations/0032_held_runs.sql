-- Held runs (ADR 0067): a run the engine could not load or reconcile is
-- held, with the reason, instead of failed or retried forever.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE runs
    ADD COLUMN held_at     timestamptz,
    ADD COLUMN held_reason text;
