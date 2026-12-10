-- name: InsertOutbox :exec
INSERT INTO outbox (event_type, subject, payload, created_at) VALUES ($1, $2, $3, $4);
