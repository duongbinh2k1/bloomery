-- Merge request verification comments (DESIGN §18.2): once a run's
-- attestation exists the server comments the verification result on each
-- merge request of the run, once.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE merge_requests ADD COLUMN verification_commented_at timestamptz;
CREATE INDEX merge_requests_uncommented_idx ON merge_requests (created_at) WHERE verification_commented_at IS NULL;
