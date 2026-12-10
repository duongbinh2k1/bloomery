-- name: Ping :one
-- Round-trips a query through the pool; used by the health check.
SELECT 1::int AS ok;
