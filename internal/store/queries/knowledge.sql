-- name: EnsureKnowledgeSyncs :exec
-- Gives every live KnowledgeSource a sync row, due now.
INSERT INTO knowledge_syncs (source_id, next_sync_at, updated_at)
SELECT r.id, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz FROM resources r
WHERE r.kind = 'KnowledgeSource' AND r.deleted_at IS NULL
ON CONFLICT (source_id) DO NOTHING;

-- name: ListDeletedKnowledgeSources :many
SELECT k.source_id FROM knowledge_syncs k JOIN resources r ON r.id = k.source_id
WHERE r.deleted_at IS NOT NULL;

-- name: DeleteKnowledgeSync :exec
DELETE FROM knowledge_syncs WHERE source_id = $1;

-- name: ClaimKnowledgeSync :one
-- A live source that is due (or changed) and not leased by another server.
SELECT k.source_id, k.generation, k.cursor, k.attempts,
       r.scope, r.name, r.generation AS resource_generation, r.spec
FROM knowledge_syncs k JOIN resources r ON r.id = k.source_id
WHERE r.deleted_at IS NULL
  AND (k.next_sync_at <= sqlc.arg(now)::timestamptz OR k.generation <> r.generation)
  AND (k.lease_until IS NULL OR k.lease_until <= sqlc.arg(now)::timestamptz)
ORDER BY k.next_sync_at, k.source_id
LIMIT 1
FOR UPDATE OF k SKIP LOCKED;

-- name: LeaseKnowledgeSync :exec
UPDATE knowledge_syncs SET lease_until = sqlc.arg(lease_until), updated_at = sqlc.arg(now) WHERE source_id = sqlc.arg(source_id);

-- name: FinishKnowledgeSync :execrows
-- Only while the caller still holds the lease it took.
UPDATE knowledge_syncs
SET generation = sqlc.arg(generation), cursor = sqlc.arg(cursor), next_sync_at = sqlc.arg(next_sync_at),
    lease_until = NULL, last_synced_at = sqlc.arg(now), attempts = 0, last_error = '',
    documents = (SELECT count(*) FROM knowledge_documents d WHERE d.source_id = sqlc.arg(source_id)),
    updated_at = sqlc.arg(now)
WHERE source_id = sqlc.arg(source_id) AND lease_until = sqlc.arg(lease_until);

-- name: FailKnowledgeSync :exec
-- The generation is taken so the backoff holds; the cleared cursor makes
-- the retry read everything.
UPDATE knowledge_syncs
SET attempts = attempts + 1, last_error = sqlc.arg(last_error), next_sync_at = sqlc.arg(next_sync_at),
    generation = sqlc.arg(generation), cursor = '',
    lease_until = NULL, updated_at = sqlc.arg(now)
WHERE source_id = sqlc.arg(source_id) AND lease_until = sqlc.arg(lease_until);

-- name: RequestKnowledgeSync :execrows
UPDATE knowledge_syncs SET next_sync_at = sqlc.arg(now), updated_at = sqlc.arg(now) WHERE source_id = sqlc.arg(source_id);

-- name: ListKnowledgeSyncs :many
SELECT * FROM knowledge_syncs WHERE source_id = ANY(sqlc.arg(source_ids)::uuid[]);

-- name: ListKnowledgeDocumentVersions :many
SELECT doc_id, version FROM knowledge_documents WHERE source_id = $1;

-- name: UpsertKnowledgeDocument :exec
INSERT INTO knowledge_documents (source_id, doc_id, version, digest, uri, title, updated_at)
VALUES (sqlc.arg(source_id), sqlc.arg(doc_id), sqlc.arg(version), sqlc.arg(digest), sqlc.arg(uri), sqlc.arg(title), sqlc.arg(now))
ON CONFLICT (source_id, doc_id) DO UPDATE
SET version = EXCLUDED.version, digest = EXCLUDED.digest, uri = EXCLUDED.uri, title = EXCLUDED.title, updated_at = EXCLUDED.updated_at;

-- name: DeleteKnowledgeChunks :exec
DELETE FROM knowledge_chunks WHERE source_id = $1 AND doc_id = $2;

-- name: InsertKnowledgeChunks :exec
INSERT INTO knowledge_chunks (source_id, doc_id, seq, heading, body)
SELECT sqlc.arg(source_id)::uuid, sqlc.arg(doc_id)::text,
       unnest(sqlc.arg(seqs)::int[]), unnest(sqlc.arg(headings)::text[]), unnest(sqlc.arg(bodies)::text[]);

-- name: DeleteKnowledgeDocuments :execrows
DELETE FROM knowledge_documents WHERE source_id = sqlc.arg(source_id) AND doc_id = ANY(sqlc.arg(doc_ids)::text[]);

-- name: DeleteKnowledgeDocumentsExcept :execrows
DELETE FROM knowledge_documents WHERE source_id = sqlc.arg(source_id) AND NOT (doc_id = ANY(sqlc.arg(keep)::text[]));

-- name: DeleteAllKnowledgeDocuments :exec
DELETE FROM knowledge_documents WHERE source_id = $1;

-- name: SearchKnowledge :many
-- Full-text search restricted to the given sources: filtering happens in
-- the query, so hidden documents never take part in ranking (ADR 0026).
SELECT c.source_id, c.doc_id, c.seq, c.heading, c.body, d.version, d.digest, d.uri, d.title,
       ts_rank_cd(c.tsv, q.query)::float8 AS score
FROM knowledge_chunks c
JOIN knowledge_documents d ON d.source_id = c.source_id AND d.doc_id = c.doc_id,
     websearch_to_tsquery('simple', sqlc.arg(query)::text) AS q(query)
WHERE c.source_id = ANY(sqlc.arg(source_ids)::uuid[]) AND c.tsv @@ q.query
ORDER BY score DESC, c.source_id, c.doc_id, c.seq
LIMIT sqlc.arg(max_results);

-- name: GetKnowledgeDocumentChunks :many
-- A document's chunks in order, for reading it whole (ADR 0026).
SELECT c.seq, c.heading, c.body, d.version, d.digest, d.uri, d.title
FROM knowledge_chunks c
JOIN knowledge_documents d ON d.source_id = c.source_id AND d.doc_id = c.doc_id
WHERE c.source_id = sqlc.arg(source_id) AND c.doc_id = sqlc.arg(doc_id)
ORDER BY c.seq
LIMIT sqlc.arg(max_chunks);

-- name: ListKnowledgeDocumentSizes :many
-- A source's documents, newest first, with the bytes of their text, for
-- queries that read every document (ADR 0052).
SELECT d.doc_id, sum(octet_length(c.body))::bigint AS bytes
FROM knowledge_documents d
JOIN knowledge_chunks c ON c.source_id = d.source_id AND c.doc_id = d.doc_id
WHERE d.source_id = sqlc.arg(source_id)
GROUP BY d.doc_id, d.updated_at
ORDER BY d.updated_at DESC, d.doc_id
LIMIT sqlc.arg(max_docs);

-- name: ListKnowledgeChunksOfDocuments :many
-- The chunks of the given documents of a source, in the given order.
SELECT c.doc_id, c.seq, c.heading, c.body, d.version, d.digest, d.uri, d.title
FROM knowledge_chunks c
JOIN knowledge_documents d ON d.source_id = c.source_id AND d.doc_id = c.doc_id
WHERE c.source_id = sqlc.arg(source_id) AND c.doc_id = ANY(sqlc.arg(doc_ids)::text[])
ORDER BY array_position(sqlc.arg(doc_ids)::text[], c.doc_id), c.seq;
