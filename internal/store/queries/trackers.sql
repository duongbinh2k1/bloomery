-- name: InsertTrackerIssue :exec
INSERT INTO tracker_issues (run_id, provider, issue_key, transitions, next_attempt_at, created_at, updated_at)
VALUES (sqlc.arg(run_id), sqlc.arg(provider), sqlc.arg(issue_key), sqlc.arg(transitions), sqlc.arg(now), sqlc.arg(now), sqlc.arg(now));

-- name: ClaimTrackerIssue :one
-- An open row whose issue does not show its run as it is: the status
-- changed or the run opened merge requests since the last sync.
SELECT t.* FROM tracker_issues t
JOIN runs r ON r.id = t.run_id
WHERE NOT t.closed AND t.next_attempt_at <= sqlc.arg(now)::timestamptz
  AND (t.shown_status <> r.status
       OR t.shown_mrs <> (SELECT count(*) FROM merge_requests m WHERE m.run_id = t.run_id))
ORDER BY t.next_attempt_at, t.run_id
LIMIT 1
FOR UPDATE OF t SKIP LOCKED;

-- name: MarkTrackerIssue :exec
UPDATE tracker_issues
SET shown_status = sqlc.arg(shown_status), shown_mrs = sqlc.arg(shown_mrs), shown_stage = sqlc.arg(shown_stage),
    closed = sqlc.arg(closed),
    attempts = 0, last_error = '', updated_at = sqlc.arg(now)
WHERE run_id = sqlc.arg(run_id);

-- name: FailTrackerIssue :exec
UPDATE tracker_issues
SET attempts = attempts + 1, last_error = sqlc.arg(last_error), closed = sqlc.arg(closed),
    next_attempt_at = sqlc.arg(next_attempt_at), updated_at = sqlc.arg(now)
WHERE run_id = sqlc.arg(run_id);

-- name: GetTrackerIssue :one
SELECT * FROM tracker_issues WHERE run_id = $1;
