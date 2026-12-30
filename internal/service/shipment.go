package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/live"
)

// ShipmentService is what is still to move from here: messages to every driver, which
// are messaging's, and the overview's figures.
type ShipmentService struct{ *core }

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

// Activity is the dashboard's recent-events feed.
func (s *ShipmentService) Activity(ctx context.Context, tenantID uuid.UUID, limit int32) ([]shipments.ActivityEntry, error) {
	return s.shipmentData.Activity(ctx, s.q.Conn(), shipments.ActivityQuery{TenantID: tenantID, Limit: limit})
}

// DeliveredToday counts the deliveries since the day began, where the companies are.
func (s *ShipmentService) DeliveredToday(ctx context.Context, tenantID uuid.UUID) (int64, error) {
	t := s.Today()
	since := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	return s.shipmentData.CountDeliveredSince(ctx, s.q.Conn(), shipments.DeliveredSince{TenantID: tenantID, ActualDelivery: database.OrNull(since)})
}

// ---------------------------------------------------------------------------
// History
// ---------------------------------------------------------------------------

// event records a change in a shipment's history and publishes it, in the
// transaction of the change, which fails without it. sh is the shipment as it
// is after the change.
func (s *ShipmentService) event(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, sh shipments.Shipment, e shipments.Change) error {
	_, err := s.record(ctx, q, tx, a, sh, e)
	return err
}

// record is event, and says whether the change is new: false when the device
// sent it before.
func (s *ShipmentService) record(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, sh shipments.Shipment, e shipments.Change) (bool, error) {
	if e.OccurredAt.IsZero() {
		e.OccurredAt = s.now()
	}
	// The company rides on the event, read once in the transaction
	// (audit D9).
	if e.Company.ID == uuid.Nil {
		t, err := s.tenantIn(ctx, q, tx, sh.TenantID)
		if err != nil {
			return false, err
		}
		e.Company = companyOf(t)
	}
	fresh, err := s.shipmentData.Record(ctx, tx, a, sh, e)
	if err != nil {
		return false, fmt.Errorf("record shipment event %s: %w", e.Type, err)
	}
	return fresh, nil
}

// liveShipment tells the company's dashboards that a shipment changed,
// once the change has committed: it subscribes to shipment.* on the bus.
// change is what happened (the event's type); the dashboard fetches what
// it shows again.
func (c *core) liveShipment(ctx context.Context, ev events.Event) {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return
	}
	c.live.Send(ctx, ev.TenantID, live.Update{Kind: live.Shipment, Data: map[string]any{
		"id":              m.ShipmentID,
		"tracking_number": m.TrackingNumber,
		"status":          m.Status,
		"status_label":    model.StatusLabel(m.Status),
		"change":          m.Type,
	}})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
