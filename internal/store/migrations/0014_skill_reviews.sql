-- Skill bundles and their approvals (ADR 0025). skill_bundles holds what
-- the server derived from a pushed bundle; a Skill is usable when its
-- current digest has an approval at its scope (or, at project scope, when
-- the bundle is tier 0). Migrations are forward-only: there is no Down section.

-- +goose Up
CREATE TABLE skill_bundles (
    digest     text        PRIMARY KEY,
    name       text        NOT NULL,
    risk_tier  integer     NOT NULL CHECK (risk_tier BETWEEN 0 AND 2),
    size_bytes bigint      NOT NULL,
    files      integer     NOT NULL,
    pushed_by  text        NOT NULL,
    pushed_at  timestamptz NOT NULL
);

CREATE TABLE skill_approvals (
    scope       text        NOT NULL,
    name        text        NOT NULL,
    digest      text        NOT NULL REFERENCES skill_bundles (digest),
    approved_by text        NOT NULL,
    approved_at timestamptz NOT NULL,
    PRIMARY KEY (scope, name, digest)
);
