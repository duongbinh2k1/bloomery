-- SCIM 2.0 provisioning (ADR 0048). Migrations are forward-only: a merged
-- migration is never edited.

-- +goose Up
CREATE TABLE scim_users (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Lowercased, the Bloomery user id (as OIDC sign-in lowercases it).
    user_name    text        NOT NULL,
    external_id  text,
    display_name text,
    active       boolean     NOT NULL,
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL,
    -- A deleted user stays as a tombstone so it stays blocked.
    deleted_at   timestamptz
);
CREATE UNIQUE INDEX scim_users_user_name ON scim_users (lower(user_name)) WHERE deleted_at IS NULL;
CREATE INDEX scim_users_by_user ON scim_users (lower(user_name));

CREATE TABLE scim_groups (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    display_name text        NOT NULL UNIQUE,
    external_id  text,
    created_at   timestamptz NOT NULL,
    updated_at   timestamptz NOT NULL
);

CREATE TABLE scim_group_members (
    group_id uuid NOT NULL REFERENCES scim_groups (id) ON DELETE CASCADE,
    user_id  uuid NOT NULL REFERENCES scim_users (id),
    PRIMARY KEY (group_id, user_id)
);
CREATE INDEX scim_group_members_user ON scim_group_members (user_id);

-- +goose Down
DROP TABLE scim_group_members;
DROP TABLE scim_groups;
DROP TABLE scim_users;
