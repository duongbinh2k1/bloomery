-- Runners, join tokens, task leases, logs and merge requests (DESIGN §12, §18; ADR 0012).
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- Single-use tokens an org-admin hands to a new runner (DESIGN §12.1).
CREATE TABLE join_tokens (
    id          uuid        PRIMARY KEY,
    token_hash  bytea       NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    pool        text        NOT NULL,
    created_by  text        NOT NULL,
    created_at  timestamptz NOT NULL,
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    runner_id   uuid
);

CREATE TABLE runners (
    id               uuid        PRIMARY KEY,
    name             text        NOT NULL,
    pool             text        NOT NULL,
    public_key       bytea       NOT NULL,
    key_id           text        NOT NULL,
    credential_hash  bytea       NOT NULL UNIQUE CHECK (octet_length(credential_hash) = 32),
    labels           text[]      NOT NULL DEFAULT '{}',
    harnesses        text[]      NOT NULL DEFAULT '{}',
    isolation        text        NOT NULL CHECK (isolation IN ('process', 'container', 'microvm')),
    -- Rank of isolation (process 1, container 2, microvm 3) for lease matching.
    isolation_rank   int         NOT NULL CHECK (isolation_rank BETWEEN 1 AND 3),
    capabilities     jsonb       NOT NULL,
    created_at       timestamptz NOT NULL,
    last_seen_at     timestamptz NOT NULL,
    revoked_at       timestamptz
);

-- What a task needs from a runner, copied from its JobSpec at enqueue time.
ALTER TABLE tasks
    ADD COLUMN pool             text NOT NULL DEFAULT 'default',
    ADD COLUMN req_harness      text NOT NULL DEFAULT '',
    ADD COLUMN req_isolation    int  NOT NULL DEFAULT 0,
    -- A fresh id per lease; Heartbeat and CompleteTask must present it.
    ADD COLUMN lease_id         uuid,
    -- The response of a completed lease, replayed on a retried CompleteTask.
    ADD COLUMN complete_key     text;

CREATE INDEX tasks_queued_pool_idx ON tasks (pool, created_at) WHERE status = 'queued';

CREATE TABLE task_logs (
    task_id     uuid        NOT NULL REFERENCES tasks (id),
    seq         bigint      NOT NULL,
    stream      text        NOT NULL CHECK (stream IN ('stdout', 'stderr', 'system')),
    data        bytea       NOT NULL,
    created_at  timestamptz NOT NULL,
    PRIMARY KEY (task_id, seq)
);

-- Merge requests opened by scm.openMergeRequest (DESIGN §18.2).
CREATE TABLE merge_requests (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id         uuid        NOT NULL REFERENCES runs (id),
    node_id        uuid        NOT NULL REFERENCES node_instances (id),
    task_id        uuid        NOT NULL REFERENCES tasks (id) UNIQUE,
    provider       text        NOT NULL,
    external_id    text        NOT NULL,
    url            text        NOT NULL,
    source_branch  text        NOT NULL,
    target_branch  text        NOT NULL,
    source_sha     text        NOT NULL,
    created_at     timestamptz NOT NULL
);
CREATE INDEX merge_requests_run_idx ON merge_requests (run_id);
