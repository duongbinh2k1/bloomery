-- Knowledge sources (ADR 0026): the documents of every KnowledgeSource,
-- split into chunks searchable with Postgres full-text search, and the
-- sync state of each source. source_id is the resource's id, which a
-- re-applied (undeleted) source keeps.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

-- generation is the resource generation last synced; a newer one forces
-- a full sync. A claimed source is leased until lease_until.
CREATE TABLE knowledge_syncs (
    source_id       uuid        PRIMARY KEY REFERENCES resources (id),
    generation      bigint      NOT NULL DEFAULT 0,
    cursor          text        NOT NULL DEFAULT '',
    next_sync_at    timestamptz NOT NULL,
    lease_until     timestamptz,
    last_synced_at  timestamptz,
    attempts        int         NOT NULL DEFAULT 0,
    last_error      text        NOT NULL DEFAULT '',
    documents       int         NOT NULL DEFAULT 0,
    updated_at      timestamptz NOT NULL
);
CREATE INDEX knowledge_syncs_due_idx ON knowledge_syncs (next_sync_at);

-- version is the connector's (blob or page version); digest is the
-- sha256 of the text, what evidence records.
CREATE TABLE knowledge_documents (
    source_id   uuid        NOT NULL REFERENCES resources (id),
    doc_id      text        NOT NULL,
    version     text        NOT NULL,
    digest      text        NOT NULL,
    uri         text        NOT NULL DEFAULT '',
    title       text        NOT NULL,
    updated_at  timestamptz NOT NULL,
    PRIMARY KEY (source_id, doc_id)
);

-- The 'simple' configuration does not stem, so it works for any language.
CREATE TABLE knowledge_chunks (
    source_id  uuid NOT NULL,
    doc_id     text NOT NULL,
    seq        int  NOT NULL,
    heading    text NOT NULL DEFAULT '',
    body       text NOT NULL,
    tsv        tsvector GENERATED ALWAYS AS (to_tsvector('simple', heading || ' ' || body)) STORED,
    PRIMARY KEY (source_id, doc_id, seq),
    FOREIGN KEY (source_id, doc_id) REFERENCES knowledge_documents (source_id, doc_id) ON DELETE CASCADE
);
CREATE INDEX knowledge_chunks_tsv_idx ON knowledge_chunks USING gin (tsv);
