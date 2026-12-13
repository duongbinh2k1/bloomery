-- Where the server itself fetched a skill bundle from (ADR 0076). A Skill
-- whose spec names a source is admitted only when its digest was fetched
-- from that source. resolved is the OCI manifest digest or the git commit.
-- Migrations are forward-only: there is no Down section.

-- +goose Up
CREATE TABLE skill_bundle_sources (
    digest     text        NOT NULL REFERENCES skill_bundles (digest),
    source     text        NOT NULL,
    resolved   text        NOT NULL,
    fetched_by text        NOT NULL,
    fetched_at timestamptz NOT NULL,
    PRIMARY KEY (digest, source)
);
