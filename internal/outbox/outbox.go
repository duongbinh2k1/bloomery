// Package outbox implements the transactional outbox dispatcher and outbound webhooks (DESIGN §21).
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// Event types written by the resource store.
const (
	TypeResourceApplied = "dev.bloomery.resource.applied"
	TypeResourceDeleted = "dev.bloomery.resource.deleted"
)

// Event is a CloudEvents-shaped record waiting for dispatch.
type Event struct {
	// Type is the CloudEvents type, dev.bloomery.<domain>.<action>.
	Type string
	// Subject is the CloudEvents subject, e.g. a resource reference.
	Subject string
	Data    any
	Time    time.Time
}

// Enqueue inserts e. Call it with the queries of the transaction that makes
// the state change, so the event is committed exactly when the change is.
func Enqueue(ctx context.Context, q *db.Queries, e Event) error {
	payload, err := json.Marshal(e.Data)
	if err != nil {
		return fmt.Errorf("enqueue %s: encode data: %w", e.Type, err)
	}
	err = q.InsertOutbox(ctx, db.InsertOutboxParams{
		EventType: e.Type, Subject: e.Subject, Payload: payload,
		CreatedAt: pgtype.Timestamptz{Time: e.Time, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("enqueue %s: %w", e.Type, err)
	}
	return nil
}
