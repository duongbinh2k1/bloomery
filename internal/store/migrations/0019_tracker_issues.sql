-- Tickets that follow their runs (ADR 0039): one row per run started from
-- a tracker issue, written in the transaction that creates the run.
-- shown_status and shown_mrs are what the issue last showed (the run's
-- status and how many merge requests it links), so a row is due only when
-- the run moved on. A row is closed once the final comment is posted (or
-- syncing gave up).
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE tracker_issues (
    run_id           uuid        PRIMARY KEY REFERENCES runs (id),
    provider         text        NOT NULL,
    issue_key        text        NOT NULL,
    shown_status     text        NOT NULL DEFAULT '',
    shown_mrs        int         NOT NULL DEFAULT 0,
    closed           boolean     NOT NULL DEFAULT false,
    attempts         int         NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL,
    last_error       text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL
);
CREATE INDEX tracker_issues_open_idx ON tracker_issues (next_attempt_at) WHERE NOT closed;
CREATE INDEX tracker_issues_issue_idx ON tracker_issues (provider, issue_key);
