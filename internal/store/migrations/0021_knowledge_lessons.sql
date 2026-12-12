-- Lessons proposed by agents (ADR 0026 step D): written in the transaction
-- that completes the task, decided by a person, and served as documents by
-- KnowledgeSources with the builtin connector "lessons" at the lesson's
-- scope. scope is absolute (project/x, unit/a/b or org); proposed_by is the
-- run's principal.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE TABLE knowledge_lessons (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    scope        text        NOT NULL,
    project      text        NOT NULL,
    run_id       uuid        NOT NULL REFERENCES runs (id),
    task_id      uuid        NOT NULL REFERENCES tasks (id),
    node_key     text        NOT NULL,
    proposed_by  text        NOT NULL,
    title        text        NOT NULL,
    body         text        NOT NULL,
    digest       text        NOT NULL,
    state        text        NOT NULL CHECK (state IN ('pending', 'approved', 'rejected')),
    decided_by   text        NOT NULL DEFAULT '',
    comment      text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL,
    decided_at   timestamptz
);
CREATE INDEX knowledge_lessons_scope_idx ON knowledge_lessons (scope, state);
CREATE INDEX knowledge_lessons_pending_idx ON knowledge_lessons (created_at) WHERE state = 'pending';
