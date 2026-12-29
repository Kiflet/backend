package service

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/phone"
)

// ShipmentService owns the shipment lifecycle: creation, edits, assignment,
// status changes, proof of delivery and the customer's view of it.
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

// ShipmentFilter narrows the shipment list (FR-031).
type ShipmentFilter struct {
	Statuses    []string
	DriverID    string
	VehicleID   string
	Priority    string
	From, To    *time.Time
	Origin      string
	Destination string
	Query       string
	Sort        string
	Page        int
	PerPage     int
}

// ShipmentSorts are the accepted sort keys: those of ListShipments, and
// created_desc, its order without one.
var ShipmentSorts = []string{
	"created_desc", "created_asc", "updated_desc", "eta_asc", "eta_desc", "status", "status_desc", "priority",
	"customer", "customer_desc", "tracking", "tracking_desc", "driver", "driver_desc", "route", "route_desc",
}

// exportPage is how many shipments a file of them all is read at a time. Each
// page sorts them all again, so it is large.
const exportPage = 5000

// Exported is every shipment a filter finds, in its order, for a file of them,
// from the copy of the database when there is one. Its page is left out. An
// error is the last thing it gives.
func (s *ShipmentService) Exported(ctx context.Context, tenantID uuid.UUID, f ShipmentFilter) iter.Seq2[db.ListShipmentsRow, error] {
	return func(yield func(db.ListShipmentsRow, error) bool) {
		list := listParams(tenantID, f)
		list.RowLimit, list.RowOffset = exportPage, 0
		for {
			var rows []db.ListShipmentsRow
			err := s.pool.FromCopy(ctx, func(ctx context.Context) (err error) {
				rows, err = s.q.ListShipments(ctx, list)
				return err
			})
			if err != nil {
				yield(db.ListShipmentsRow{}, err)
				return
			}
			for _, row := range rows {
				if !yield(row, nil) {
					return
				}
			}
			if len(rows) < exportPage {
				return
			}
			list.RowOffset += exportPage
		}
	}
}

// List returns a page of shipments and the total matching.
func (s *ShipmentService) List(ctx context.Context, tenantID uuid.UUID, f ShipmentFilter) ([]db.ListShipmentsRow, int64, error) {
	list := listParams(tenantID, f)
	rows, err := s.q.ListShipments(ctx, list)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.q.CountShipments(ctx, db.CountShipmentsParams{
		TenantID: list.TenantID, Statuses: list.Statuses, DriverID: list.DriverID, VehicleID: list.VehicleID,
		Priority: list.Priority, DateFrom: list.DateFrom, DateTo: list.DateTo, Origin: list.Origin,
		Destination: list.Destination, Query: list.Query,
	})
	return rows, total, err
}

// listParams are a filter as ListShipments takes it.
func listParams(tenantID uuid.UUID, f ShipmentFilter) db.ListShipmentsParams {
	limit, offset := pageBounds(f.Page, f.PerPage)
	statuses := []string{}
	for _, st := range f.Statuses {
		if model.IsValidStatus(st) {
			statuses = append(statuses, st)
		}
	}
	if !contains(ShipmentSorts, f.Sort) {
		f.Sort = "created_desc"
	}
	var from, to *time.Time
	if f.From != nil {
		from = database.OrNull(*f.From)
	}
	if f.To != nil {
		to = database.OrNull(*f.To)
	}
	var priority *string
	if contains(model.Priorities, f.Priority) {
		priority = &f.Priority
	}
	// Phones are stored as 09…: a number typed as +251… finds them too.
	query := strings.TrimSpace(f.Query)
	if local, err := phone.Normalize(query); err == nil {
		query = local
	}

	return db.ListShipmentsParams{
		TenantID:    tenantID,
		Statuses:    statuses,
		DriverID:    database.OrNull(toUUID(f.DriverID)),
		VehicleID:   database.OrNull(toUUID(f.VehicleID)),
		Priority:    priority,
		DateFrom:    from,
		DateTo:      to,
		Origin:      toText(strings.TrimSpace(f.Origin)),
		Destination: toText(strings.TrimSpace(f.Destination)),
		Query:       toText(database.EscapeLike(query)),
		Sort:        f.Sort,
		RowLimit:    limit,
		RowOffset:   offset,
	}
}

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

// ShipmentDetail is everything the shipment page shows.
type ShipmentDetail struct {
	Shipment shipments.Shipment
	Driver   *db.User
	// LastSync is when the driver's phone last synced.
	LastSync *time.Time
	Vehicle  *fleet.Vehicle
	Events   []shipments.Event
	POD      *db.GetPODByShipmentIDRow
	// Route is the trip's newest routePoints positions, oldest first.
	Route []db.ListShipmentRouteRow
	// RouteCapped says older positions were left out of Route.
	RouteCapped bool
	// Next lists the status changes a dispatcher can make from here.
	Next []string
}

// The shipment page draws a trip's newest 2,000 positions (about a day and a
// half of driving at one a minute). The CSV export has every one.
const (
	routePoints  = 2000
	exportPoints = 200000
)

// Detail assembles the shipment page.
func (s *ShipmentService) Detail(ctx context.Context, tenantID, id uuid.UUID) (*ShipmentDetail, error) {
	return s.detail(ctx, tenantID, id, routePoints)
}

// Overview is Detail with only the last position of the trail, for a
// client that draws the trail from Trail, once, and asks for the rest at
// every change.
func (s *ShipmentService) Overview(ctx context.Context, tenantID, id uuid.UUID) (*ShipmentDetail, error) {
	return s.detail(ctx, tenantID, id, 1)
}

func (s *ShipmentService) detail(ctx context.Context, tenantID, id uuid.UUID, points int32) (*ShipmentDetail, error) {
	sh, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	d := &ShipmentDetail{Shipment: sh, Next: model.AllowedTransitions(sh.Status, model.ActorDispatcher)}
	if sh.DriverID != nil {
		if u, err := s.user(ctx, s.q, tenantID, *sh.DriverID); err == nil {
			d.Driver = &u
		} else if !IsNotFound(err) {
			return nil, err
		}
		if m, err := s.q.GetSyncMetadata(ctx, *sh.DriverID); err == nil {
			d.LastSync = m.LastSyncAt
		} else if !isNoRows(err) {
			return nil, err
		}
	}
	if sh.VehicleID != nil {
		if v, err := s.fleet.Vehicle(ctx, s.q.Conn(), tenantID, *sh.VehicleID); err == nil {
			d.Vehicle = &v
		} else if !IsNotFound(err) {
			return nil, err
		}
	}
	if d.Events, err = s.Events(ctx, tenantID, id); err != nil {
		return nil, err
	}
	if pod, err := s.q.GetPODByShipmentID(ctx, db.GetPODByShipmentIDParams{ShipmentID: id, TenantID: tenantID}); err == nil {
		d.POD = &pod
	} else if !isNoRows(err) {
		return nil, err
	}
	if d.Route, err = s.route(ctx, sh, points); err != nil {
		return nil, err
	}
	d.RouteCapped = len(d.Route) == int(points)
	return d, nil
}

// Events is a shipment's history, oldest first.
func (s *ShipmentService) Events(ctx context.Context, tenantID, id uuid.UUID) ([]shipments.Event, error) {
	return s.shipmentData.Events(ctx, s.q.Conn(), shipments.EventsQuery{ShipmentID: id, TenantID: tenantID})
}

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

// StatusCounts returns how many shipments are in each status.
func (s *ShipmentService) StatusCounts(ctx context.Context, tenantID uuid.UUID) (map[string]int64, error) {
	rows, err := s.shipmentData.CountByStatus(ctx, s.q.Conn(), tenantID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Status] = r.Total
	}
	return out, nil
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

func derefInt(p *int32) int32 {
	if p == nil {
		return 0
	}
	return *p
}
