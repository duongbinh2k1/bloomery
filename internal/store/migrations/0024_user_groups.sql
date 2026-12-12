-- Identity provider group memberships (ADR 0043). Migrations are forward-only.

-- +goose Up
CREATE TABLE user_groups (
    user_id    text        NOT NULL,
    group_name text        NOT NULL,
    -- oidc: seen at sign-in; scim later.
    source     text        NOT NULL,
    synced_at  timestamptz NOT NULL,
    expires_at timestamptz,
    PRIMARY KEY (user_id, source, group_name)
);
CREATE INDEX user_groups_group ON user_groups (group_name);

-- +goose Down
DROP TABLE user_groups;
