-- Evidence (DESIGN §19, ADR 0006): attestations by run, server signing keys.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

ALTER TABLE attestations
    ADD COLUMN run_id uuid NOT NULL,
    ADD COLUMN key_id text NOT NULL;
CREATE INDEX attestations_run_idx ON attestations (run_id, created_at);
-- One attestation per subject and predicate: completion and node/run
-- finish are idempotent.
CREATE UNIQUE INDEX attestations_subject_uniq ON attestations (subject_kind, subject_id, predicate_type);

-- Public keys the server signed with, kept after rotation so old bundles
-- still carry the key valid when they were signed.
CREATE TABLE server_keys (
    key_id      text        PRIMARY KEY,
    public_key  bytea       NOT NULL,
    created_at  timestamptz NOT NULL
);
