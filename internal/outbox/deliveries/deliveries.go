// Package deliveries lets operators inspect event deliveries and queue a
// delivery again (DESIGN §21). Org-admin only.
package deliveries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/duongbinh2k1/bloomery/internal/audit"
	"github.com/duongbinh2k1/bloomery/internal/authz"
	"github.com/duongbinh2k1/bloomery/internal/outbox"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/store"
	"github.com/duongbinh2k1/bloomery/internal/store/db"
)

// EventRedelivered is emitted when an operator queues a delivery again.
const EventRedelivered = "dev.bloomery.delivery.redelivered"

// MaxPage bounds one listing.
const MaxPage = 500

// Statuses a delivery can have.
var Statuses = []string{"pending", "succeeded", "failed"}

// Service implements the operator calls.
type Service struct {
	st  *store.Store
	az  authz.Authorizer
	now func() time.Time
}

// New returns the service.
func New(st *store.Store, az authz.Authorizer) *Service {
	return &Service{st: st, az: az, now: time.Now}
}

func (s *Service) authorize(ctx context.Context, actor string) error {
	d, err := s.az.Authorize(ctx, authz.Subject{ID: actor}, authz.ActionRunnerAdmin, authz.Target{Kind: "Delivery", Scope: "org"})
	if err != nil {
		return fmt.Errorf("authorize: %w", err)
	}
	if !d.Allowed {
		return resource.Reject("deliveries", resource.ReasonForbidden, "", "%s: %s", actor, d.Reason)
	}
	return nil
}

// Filter selects deliveries; zero values match everything.
type Filter struct {
	Status, Sink string
	// Before pages backwards: only ids below it.
	Before int64
	Max    int
}

// List returns deliveries, newest first.
func (s *Service) List(ctx context.Context, actor string, f Filter) ([]db.ListDeliveriesRow, error) {
	if err := s.authorize(ctx, actor); err != nil {
		return nil, err
	}
	if f.Status != "" && f.Status != Statuses[0] && f.Status != Statuses[1] && f.Status != Statuses[2] {
		return nil, resource.Reject("deliveries", resource.ReasonInvalid, "status", "must be one of %v", Statuses)
	}
	if f.Max <= 0 || f.Max > MaxPage {
		f.Max = MaxPage
	}
	rows, err := s.st.Queries().ListDeliveries(ctx, db.ListDeliveriesParams{Status: f.Status, Sink: f.Sink,
		Before: f.Before, Max: int32(f.Max)}) //nolint:gosec // bounded by MaxPage
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	return rows, nil
}

// Redeliver queues delivery id for an attempt now, whatever its status.
func (s *Service) Redeliver(ctx context.Context, actor string, id int64) (db.WebhookDelivery, error) {
	if err := s.authorize(ctx, actor); err != nil {
		return db.WebhookDelivery{}, err
	}
	var out db.WebhookDelivery
	err := s.st.InTx(ctx, func(q *db.Queries) error {
		now := s.now()
		row, err := q.Redeliver(ctx, db.RedeliverParams{Now: pgtype.Timestamptz{Time: now, Valid: true}, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("delivery %d: %w", id, resource.ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("redeliver: %w", err)
		}
		out = row
		org, err := q.GetLiveOrganization(ctx)
		if err != nil {
			return fmt.Errorf("load organization: %w", err)
		}
		data := map[string]any{"deliveryId": id, "sink": row.Sink, "outboxId": row.OutboxID}
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		target := fmt.Sprintf("delivery/%d", id)
		if _, err := audit.Append(ctx, q, audit.Entry{OrgID: org.ID, Time: now, Actor: actor, Action: "delivery.redeliver",
			Target: target, Data: raw}); err != nil {
			return err
		}
		data["actor"] = actor
		return outbox.Enqueue(ctx, q, outbox.Event{Type: EventRedelivered, Subject: target, Data: data, Time: now})
	})
	return out, err
}
