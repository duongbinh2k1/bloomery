-- Retention (ADR 0071): indexes for the job that deletes dispatched outbox
-- rows, finished deliveries and idempotency keys past their retention, so
-- each bounded batch finds its oldest rows without scanning the table.
-- Undispatched rows and pending deliveries are never in these indexes.
-- Migrations are forward-only: there is no Down section, and a merged
-- migration is never edited. Add a new numbered file instead.

-- +goose Up

CREATE INDEX outbox_dispatched_at_idx ON outbox (dispatched_at) WHERE dispatched_at IS NOT NULL;
CREATE INDEX webhook_deliveries_finished_at_idx ON webhook_deliveries (finished_at) WHERE status <> 'pending';
CREATE INDEX idempotency_keys_created_at_idx ON idempotency_keys (created_at);
