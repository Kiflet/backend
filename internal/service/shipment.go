package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// ShipmentService is what is still to move from here: a load's GPS trail, which is
// tracking's; proof of delivery, the proof module's; messages to every driver,
// messaging's; and the overview's figures.
type ShipmentService struct {
	*core
	media *MediaService
}

func (s *ShipmentService) lock(ctx context.Context, q *db.Queries, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	sh, err := s.shipmentData.GetForUpdate(ctx, q.Conn(), tenantID, id)
	if isNoRows(err) {
		return sh, notFound("Shipment not found.")
	}
	if err == nil {
		err = CheckVersion(ctx, sh.Version)
	}
	return sh, err
}

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

// Get loads one shipment of a tenant.
func (s *ShipmentService) Get(ctx context.Context, tenantID, id uuid.UUID) (shipments.Shipment, error) {
	sh, err := s.shipmentData.Get(ctx, s.q.Conn(), tenantID, id)
	if isNoRows(err) {
		return sh, notFound("Shipment not found.")
	}
	return sh, err
}

// ByNumber finds a company's shipment by its tracking number.
func (s *ShipmentService) ByNumber(ctx context.Context, tenantID uuid.UUID, number string) (shipments.Shipment, error) {
	sh, err := s.shipmentData.ByTrackingNumber(ctx, s.q.Conn(), strings.ToUpper(strings.TrimSpace(number)))
	// Another company's shipment is no more to be found than one that
	// doesn't exist.
	if isNoRows(err) || (err == nil && sh.TenantID != tenantID) {
		return shipments.Shipment{}, notFound("Shipment not found.")
	}
	return sh, err
}

// The shipment page draws a trip's newest 2,000 positions (about a day and a
// half of driving at one a minute). The CSV export has every one.
const (
	routePoints  = 2000
	exportPoints = 200000
)

// Positions is every recorded position of a shipment's trip, oldest first, for
// the location export (AC-030.7), from the copy of the database when there is
// one.
func (s *ShipmentService) Positions(ctx context.Context, tenantID, id uuid.UUID) (sh shipments.Shipment, pts []db.ListShipmentRouteRow, err error) {
	err = s.pool.FromCopy(ctx, func(ctx context.Context) error {
		if sh, err = s.Get(ctx, tenantID, id); err != nil {
			return err
		}
		pts, err = s.route(ctx, sh, exportPoints)
		return err
	})
	return sh, pts, err
}

// Trail is the shipment's GPS trail as its page draws it (the newest
// routePoints positions, oldest first), and whether older ones were left
// out.
func (s *ShipmentService) Trail(ctx context.Context, tenantID, id uuid.UUID) (pts []db.ListShipmentRouteRow, capped bool, err error) {
	sh, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return nil, false, err
	}
	pts, err = s.route(ctx, sh, routePoints)
	return pts, len(pts) == routePoints, err
}

func (s *ShipmentService) route(ctx context.Context, sh shipments.Shipment, max int32) ([]db.ListShipmentRouteRow, error) {
	start, end := shipmentWindow(sh, s.now())
	since := start // the load may be booked after it left
	if sh.CreatedAt.Before(since) {
		since = sh.CreatedAt
	}
	return s.q.ListShipmentRoute(ctx, db.ListShipmentRouteParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: sh.DriverID,
		NotBefore: since, WindowStart: start, WindowEnd: end, MaxPoints: max,
	})
}

// shipmentWindow is the span during which the shipment was on its driver's
// truck, for attributing the driver's GPS track to it.
func shipmentWindow(sh shipments.Shipment, now time.Time) (time.Time, time.Time) {
	start := sh.CreatedAt
	if sh.PickedUpAt != nil {
		start = *sh.PickedUpAt
	}
	end := now
	if sh.ActualDelivery != nil {
		end = *sh.ActualDelivery
	} else if model.IsFinalStatus(sh.Status) && sh.StatusChangedAt != nil {
		end = *sh.StatusChangedAt
	}
	return start, end
}

// Activity is the dashboard's recent-events feed.
func (s *ShipmentService) Activity(ctx context.Context, tenantID uuid.UUID, limit int32) ([]shipments.ActivityEntry, error) {
	return s.shipmentData.Activity(ctx, s.q.Conn(), shipments.ActivityQuery{TenantID: tenantID, Limit: limit})
}

// DeliveredSince counts deliveries since a moment, for "delivered today".
func (s *ShipmentService) DeliveredSince(ctx context.Context, tenantID uuid.UUID, since time.Time) (int64, error) {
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
func (c *core) liveShipment(_ context.Context, ev events.Event) {
	m, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return
	}
	c.publish(ev.TenantID, "shipment", map[string]any{
		"id":              m.ShipmentID,
		"tracking_number": m.TrackingNumber,
		"status":          m.Status,
		"status_label":    model.StatusLabel(m.Status),
		"change":          m.Type,
	})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
