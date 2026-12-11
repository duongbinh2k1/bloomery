-- SCM identity links (ADR 0029): which Bloomery user an SCM login belongs
-- to, proven by the user commenting a one-time code as that login. Only
-- the sha256 of a code is stored. Logins are stored lowercase.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE scm_identities (
    provider   text        NOT NULL,
    login      text        NOT NULL,
    user_id    text        NOT NULL,
    linked_at  timestamptz NOT NULL,
    PRIMARY KEY (provider, login),
    UNIQUE (provider, user_id)
);

CREATE TABLE scm_link_codes (
    digest      bytea       PRIMARY KEY CHECK (octet_length(digest) = 32),
    provider    text        NOT NULL,
    login       text        NOT NULL,
    user_id     text        NOT NULL,
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL
);
CREATE INDEX scm_link_codes_user_idx ON scm_link_codes (provider, user_id);
