-- Approval requests in chat (ADR 0037): one row per visit of a human node
-- waiting for approval in a project with spec.chat. message_id is null
-- until the message is posted; approvals counts the decisions the message
-- shows, so a new decision makes the row due for an update. A row is
-- closed once its final state is shown (or posting gave up).
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE chat_messages (
    node_id          uuid        PRIMARY KEY REFERENCES node_instances (id),
    run_id           uuid        NOT NULL REFERENCES runs (id),
    provider         text        NOT NULL,
    channel          text        NOT NULL,
    message_id       text,
    approvals        int         NOT NULL DEFAULT 0,
    closed           boolean     NOT NULL DEFAULT false,
    attempts         int         NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL,
    last_error       text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL
);
CREATE INDEX chat_messages_open_idx ON chat_messages (next_attempt_at) WHERE NOT closed;
CREATE INDEX chat_messages_run_idx ON chat_messages (run_id);
