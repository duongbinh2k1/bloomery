-- Evidence status on merge request commits (ADR 0060): once a run's
-- attestation exists the server sets a commit status on the commit each
-- merge request of the run was opened at, retried with backoff on its own,
-- apart from the verification comment.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE merge_requests
    ADD COLUMN check_reported_at timestamptz,
    ADD COLUMN check_attempts    integer     NOT NULL DEFAULT 0,
    ADD COLUMN check_retry_at    timestamptz;
-- Merge requests already commented on predate the status: none is set on
-- them when the server is upgraded.
UPDATE merge_requests SET check_reported_at = verification_commented_at WHERE verification_commented_at IS NOT NULL;
CREATE INDEX merge_requests_unchecked_idx ON merge_requests (created_at) WHERE check_reported_at IS NULL;
