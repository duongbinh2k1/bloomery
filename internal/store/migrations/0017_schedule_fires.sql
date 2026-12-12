-- Scheduled runs (ADR 0036): one row per slot a project schedule claimed,
-- inserted in the transaction that starts the run (or records why none
-- started), so several replicas start a slot at most once. The latest row
-- of a schedule is where the next slot is computed from.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE schedule_fires (
    project_id  uuid        NOT NULL REFERENCES resources (id),
    schedule    text        NOT NULL,
    slot        timestamptz NOT NULL,
    outcome     text        NOT NULL CHECK (outcome IN ('started', 'skipped', 'rejected')),
    run_id      uuid        REFERENCES runs (id),
    detail      text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL,
    PRIMARY KEY (project_id, schedule, slot),
    CHECK ((outcome = 'started') = (run_id IS NOT NULL))
);
