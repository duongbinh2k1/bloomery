-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- Declarative resources (DESIGN §6.2). Every spec change bumps generation
-- and writes an immutable row to resource_revisions.
CREATE TABLE resources (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    kind        text        NOT NULL,
    scope       text        NOT NULL,
    name        text        NOT NULL,
    generation  bigint      NOT NULL DEFAULT 1 CHECK (generation >= 1),
    spec        jsonb       NOT NULL,
    status      jsonb       NOT NULL DEFAULT '{}',
    labels      jsonb       NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,
    CONSTRAINT resources_kind_scope_name_key UNIQUE (kind, scope, name)
);

CREATE TABLE resource_revisions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    resource_id  uuid        NOT NULL REFERENCES resources (id),
    generation   bigint      NOT NULL CHECK (generation >= 1),
    spec         jsonb       NOT NULL,
    labels       jsonb       NOT NULL DEFAULT '{}',
    created_by   text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT resource_revisions_resource_generation_key UNIQUE (resource_id, generation)
);

-- Append-only, hash-chained per org (DESIGN §20):
-- hash = sha256(prev_hash || JCS(entry)). prev_hash is NULL for the first
-- entry of an org's chain. Revoking UPDATE/DELETE from the app role is M5.
CREATE TABLE audit_log (
    id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id     uuid        NOT NULL,
    ts         timestamptz NOT NULL DEFAULT now(),
    actor      text        NOT NULL,
    action     text        NOT NULL,
    target     text        NOT NULL,
    data       jsonb       NOT NULL DEFAULT '{}',
    prev_hash  bytea       CHECK (prev_hash IS NULL OR octet_length(prev_hash) = 32),
    hash       bytea       NOT NULL CHECK (octet_length(hash) = 32)
);
CREATE INDEX audit_log_org_id_id_idx ON audit_log (org_id, id);

-- Transactional outbox (DESIGN §21): written in the same transaction as the
-- state change, read by the dispatcher with SKIP LOCKED.
CREATE TABLE outbox (
    id             bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_type     text        NOT NULL,
    subject        text        NOT NULL,
    payload        jsonb       NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    dispatched_at  timestamptz
);
CREATE INDEX outbox_pending_idx ON outbox (id) WHERE dispatched_at IS NULL;
