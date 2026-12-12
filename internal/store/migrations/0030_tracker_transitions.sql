-- Jira transitions (ADR 0064): the statuses a ticket moves to at each
-- stage of its run, frozen when the run starts, and the last stage shown.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE tracker_issues
    ADD COLUMN transitions jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN shown_stage text  NOT NULL DEFAULT '';
