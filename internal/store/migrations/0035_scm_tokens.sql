-- SCM tokens (ADR 0070): every token the server issues for a lease that
-- the provider can revoke, so it is revoked when its lease ends even if no
-- runner completes the task. Token values are never stored.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE scm_tokens (
    -- provider is the SCM plugin's name (Project.spec.repo.provider);
    -- token_id is scm.Token.ID, unique within it.
    provider     text        NOT NULL,
    token_id     text        NOT NULL,
    task_id      uuid        NOT NULL REFERENCES tasks (id),
    lease_id     uuid        NOT NULL,
    repo_url     text        NOT NULL,
    issued_at    timestamptz NOT NULL,
    -- NULL when the token does not expire.
    expires_at   timestamptz,
    -- The last revocation that did not succeed, so the next step tries
    -- other tokens first.
    attempted_at timestamptz,
    revoked_at   timestamptz,
    PRIMARY KEY (provider, token_id)
);

CREATE INDEX scm_tokens_live ON scm_tokens (issued_at) WHERE revoked_at IS NULL;
CREATE INDEX scm_tokens_task ON scm_tokens (task_id);
