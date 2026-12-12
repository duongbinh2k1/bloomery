-- name: InsertKnowledgeLesson :one
INSERT INTO knowledge_lessons (scope, project, run_id, task_id, node_key, proposed_by, title, body, digest, state, created_at)
VALUES (sqlc.arg(scope), sqlc.arg(project), sqlc.arg(run_id), sqlc.arg(task_id), sqlc.arg(node_key), sqlc.arg(proposed_by),
        sqlc.arg(title), sqlc.arg(body), sqlc.arg(digest), 'pending', sqlc.arg(now))
RETURNING id;

-- name: GetKnowledgeLessonForUpdate :one
SELECT * FROM knowledge_lessons WHERE id = $1 FOR UPDATE;

-- name: DecideKnowledgeLesson :exec
UPDATE knowledge_lessons
SET state = sqlc.arg(state), decided_by = sqlc.arg(decided_by), comment = sqlc.arg(comment), decided_at = sqlc.arg(now)
WHERE id = sqlc.arg(id);

-- name: ListKnowledgeLessons :many
-- Newest first; an empty state or scope matches any.
SELECT * FROM knowledge_lessons
WHERE (sqlc.arg(state)::text = '' OR state = sqlc.arg(state)::text)
  AND (sqlc.arg(scope)::text = '' OR scope = sqlc.arg(scope)::text)
ORDER BY created_at DESC, id
LIMIT sqlc.arg(max_rows);

-- name: ListApprovedLessons :many
-- What a lessons source at scope serves, oldest first.
SELECT id, title, body, digest, project, run_id, decided_by, decided_at FROM knowledge_lessons
WHERE scope = $1 AND state = 'approved'
ORDER BY decided_at, id
LIMIT sqlc.arg(max_rows);

-- name: RequestLessonSyncs :exec
-- Makes the lessons sources at scope due now, after a decision.
UPDATE knowledge_syncs SET next_sync_at = sqlc.arg(now), updated_at = sqlc.arg(now)
WHERE source_id IN (SELECT r.id FROM resources r
                    WHERE r.kind = 'KnowledgeSource' AND r.scope = sqlc.arg(scope) AND r.deleted_at IS NULL
                      AND r.spec->>'connector' = 'lessons');
