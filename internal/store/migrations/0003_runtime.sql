-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- Runtime state of the engine (DESIGN §7.3). Every state table has a version
-- column for optimistic locking. Timers are rows of run_wakeups with a future
-- due_at (DESIGN §9.2), so there is no separate timers table.

CREATE TABLE runs (
    id                   uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id               uuid        NOT NULL,
    project_id           uuid        NOT NULL REFERENCES resources (id),
    project              text        NOT NULL,
    workflow             text        NOT NULL,
    workflow_rev_id      uuid        NOT NULL REFERENCES resource_revisions (id),
    snapshot             jsonb       NOT NULL,
    status               text        NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'canceled')),
    inputs               jsonb       NOT NULL DEFAULT '{}',
    triggered_by         text        NOT NULL,
    parent_run_id        uuid        REFERENCES runs (id),
    depth                int         NOT NULL DEFAULT 0 CHECK (depth >= 0),
    branch               text        NOT NULL,
    budget_usd           numeric,
    cost_usd             numeric     NOT NULL DEFAULT 0,
    error                jsonb,
    cancel_requested_by  text,
    cancel_reason        text,
    created_at           timestamptz NOT NULL,
    started_at           timestamptz,
    finished_at          timestamptz,
    version              bigint      NOT NULL DEFAULT 1
);
CREATE INDEX runs_project_created_idx ON runs (project, created_at DESC, id DESC);
CREATE INDEX runs_active_idx ON runs (id) WHERE status IN ('pending', 'running');

CREATE TABLE node_instances (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id          uuid        NOT NULL REFERENCES runs (id),
    node_key        text        NOT NULL,
    visit           int         NOT NULL CHECK (visit >= 1),
    item_index      int,
    parent_node_id  uuid        REFERENCES node_instances (id),
    type            text        NOT NULL,
    status          text        NOT NULL CHECK (status IN (
                        'pending', 'ready', 'running', 'succeeded', 'failed', 'rejected',
                        'waiting_approval', 'waiting_signal', 'blocked', 'canceled', 'skipped')),
    outputs         jsonb       NOT NULL DEFAULT '{}',
    error           jsonb,
    -- Reviewers' comments that sent the run back to this node (DESIGN §11.3).
    feedback        text        NOT NULL DEFAULT '',
    triggered_by    text        NOT NULL,
    cost_usd        numeric     NOT NULL DEFAULT 0,
    budget_usd      numeric,
    ready_at        timestamptz NOT NULL,
    started_at      timestamptz,
    finished_at     timestamptz,
    version         bigint      NOT NULL DEFAULT 1,
    CONSTRAINT node_instances_activation_key UNIQUE NULLS NOT DISTINCT (run_id, node_key, visit, item_index)
);
CREATE INDEX node_instances_run_idx ON node_instances (run_id);
CREATE INDEX node_instances_waiting_approval_idx ON node_instances (run_id) WHERE status = 'waiting_approval';

CREATE TABLE tasks (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id           uuid        NOT NULL REFERENCES node_instances (id),
    run_id            uuid        NOT NULL REFERENCES runs (id),
    kind              text        NOT NULL CHECK (kind IN ('agent', 'script', 'integrate', 'action')),
    status            text        NOT NULL CHECK (status IN ('queued', 'leased', 'running', 'succeeded', 'failed', 'canceled')),
    jobspec           jsonb       NOT NULL,
    jobspec_digest    bytea       NOT NULL CHECK (octet_length(jobspec_digest) = 32),
    runner_id         uuid,
    lease_expires_at  timestamptz,
    lease_count       int         NOT NULL DEFAULT 0,
    attempt           int         NOT NULL DEFAULT 1 CHECK (attempt >= 1),
    idempotency_key   text        NOT NULL,
    result            jsonb,
    error             jsonb,
    cost_usd          numeric     NOT NULL DEFAULT 0,
    created_at        timestamptz NOT NULL,
    started_at        timestamptz,
    finished_at       timestamptz,
    version           bigint      NOT NULL DEFAULT 1,
    CONSTRAINT tasks_idempotency_key_key UNIQUE (idempotency_key)
);
CREATE INDEX tasks_run_idx ON tasks (run_id);
CREATE INDEX tasks_queued_idx ON tasks (kind, created_at) WHERE status = 'queued';
CREATE INDEX tasks_leased_idx ON tasks (lease_expires_at) WHERE status IN ('leased', 'running');

CREATE TABLE approvals (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id     uuid        NOT NULL REFERENCES node_instances (id),
    run_id      uuid        NOT NULL REFERENCES runs (id),
    user_id     text        NOT NULL,
    decision    text        NOT NULL CHECK (decision IN ('approve', 'reject')),
    comment     text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL,
    CONSTRAINT approvals_node_user_key UNIQUE (node_id, user_id)
);
CREATE INDEX approvals_run_idx ON approvals (run_id);

CREATE TABLE signals (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id            uuid        NOT NULL REFERENCES runs (id),
    name              text        NOT NULL,
    payload           jsonb       NOT NULL DEFAULT '{}',
    sent_by           text        NOT NULL,
    consumed_by_node  uuid        REFERENCES node_instances (id),
    created_at        timestamptz NOT NULL
);
CREATE INDEX signals_run_idx ON signals (run_id);

-- One pending wakeup per run; due_at in the future is a timer.
CREATE TABLE run_wakeups (
    run_id  uuid        PRIMARY KEY REFERENCES runs (id),
    due_at  timestamptz NOT NULL
);
CREATE INDEX run_wakeups_due_idx ON run_wakeups (due_at);

CREATE TABLE artifacts (
    id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id      uuid        NOT NULL REFERENCES runs (id),
    node_id     uuid        NOT NULL REFERENCES node_instances (id),
    task_id     uuid        REFERENCES tasks (id),
    name        text        NOT NULL,
    path        text        NOT NULL,
    sha256      bytea       NOT NULL CHECK (octet_length(sha256) = 32),
    size        bigint      NOT NULL CHECK (size >= 0),
    store_uri   text        NOT NULL,
    media_type  text        NOT NULL,
    -- Small artifacts the server generates itself (e.g. retro-<node>.md) are
    -- stored inline until the ArtifactStore plugin exists.
    content     bytea,
    created_at  timestamptz NOT NULL
);
CREATE INDEX artifacts_run_idx ON artifacts (run_id);

CREATE TABLE attestations (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_kind    text        NOT NULL,
    subject_id      uuid        NOT NULL,
    predicate_type  text        NOT NULL,
    envelope        jsonb       NOT NULL,
    digest          bytea       NOT NULL CHECK (octet_length(digest) = 32),
    created_at      timestamptz NOT NULL
);
CREATE INDEX attestations_subject_idx ON attestations (subject_kind, subject_id);

-- Idempotency-Key handling for state-changing RPCs that are not naturally
-- idempotent (DESIGN §24).
CREATE TABLE idempotency_keys (
    actor         text        NOT NULL,
    method        text        NOT NULL,
    key           text        NOT NULL,
    request_hash  bytea       NOT NULL CHECK (octet_length(request_hash) = 32),
    response      jsonb       NOT NULL,
    created_at    timestamptz NOT NULL,
    PRIMARY KEY (actor, method, key)
);
