-- Inbound webhook deliveries already handled, by the provider's delivery
-- id: a replayed delivery is ignored (DESIGN §28). Rows older than
-- InboundDeliveryRetention are pruned when new deliveries arrive.
-- Migrations are forward-only: there is no Down section.

-- +goose Up
CREATE TABLE inbound_deliveries (
    provider    text        NOT NULL,
    project     text        NOT NULL,
    delivery_id text        NOT NULL,
    received_at timestamptz NOT NULL,
    PRIMARY KEY (provider, project, delivery_id)
);
CREATE INDEX inbound_deliveries_received_at ON inbound_deliveries (received_at);
