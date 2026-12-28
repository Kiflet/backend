package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// TrackingService records driver positions and serves the live map
// (FR-025–028).
type TrackingService struct {
	*core
	// moved is what the dashboards are yet to be told (RunLive).
	moved livePositions
}

// Driver connectivity on the map: live within 15 minutes, stale within four
// hours (the offline-alert threshold), offline beyond.
const (
	liveWindow  = 15 * time.Minute
	staleWindow = 4 * time.Hour
)

// DriverPin is a driver's last known position on the dispatcher map.
type DriverPin struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Phone    string     `json:"phone"`
	Lat      float64    `json:"lat"`
	Lng      float64    `json:"lng"`
	SpeedKPH float64    `json:"speed_kph"`
	Battery  *int32     `json:"battery"`
	At       time.Time  `json:"at"`
	LastSync *time.Time `json:"last_sync"`
	Paused   bool       `json:"paused"`
	// PowerSaving: the phone records a position every 15 minutes.
	PowerSaving bool   `json:"power_saving"`
	State       string `json:"state"`
	// Region is the region of the nearest known town, for the map filter.
	Region string `json:"region"`
}

// ShipmentPin is an active shipment on the map: its destination, and the
// line from where it was collected.
type ShipmentPin struct {
	ID             string     `json:"id"`
	TrackingNumber string     `json:"tracking_number"`
	Status         string     `json:"status"`
	StatusLabel    string     `json:"status_label"`
	Priority       string     `json:"priority"`
	Customer       string     `json:"customer"`
	Origin         string     `json:"origin"`
	OriginLat      *float64   `json:"origin_lat"`
	OriginLng      *float64   `json:"origin_lng"`
	Destination    string     `json:"destination"`
	Lat            *float64   `json:"lat"`
	Lng            *float64   `json:"lng"`
	ETA            *time.Time `json:"eta"`
	DriverID       string     `json:"driver_id"`
	DriverName     string     `json:"driver_name"`
	// Progress is how far along its route it is, in percent (Progress).
	Progress *int `json:"progress"`
	// Regions are the regions of the origin and the destination, for the
	// map filter.
	Regions []string `json:"regions"`
}

// MapData is everything the live map draws.
type MapData struct {
	Drivers   []DriverPin   `json:"drivers"`
	Shipments []ShipmentPin `json:"shipments"`
}

// ConnectionState classifies how recently a device was heard from.
func ConnectionState(last time.Time, now time.Time) string {
	switch age := now.Sub(last); {
	case last.IsZero():
		return "never"
	case age <= liveWindow:
		return "live"
	case age <= staleWindow:
		return "stale"
	default:
		return "offline"
	}
}

// Drivers are the company's active drivers where they were last seen,
// within a week.
func (s *TrackingService) Drivers(ctx context.Context, tenantID pgtype.UUID) ([]DriverPin, error) {
	locs, err := s.q.GetLatestDriverLocations(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	pins := make([]DriverPin, 0, len(locs))
	for _, l := range locs {
		last := l.RecordedAt.Time
		if l.LastSyncAt.Valid && l.LastSyncAt.Time.After(last) {
			last = l.LastSyncAt.Time
		}
		pins = append(pins, DriverPin{
			ID: l.DriverID.String(), Name: l.DriverName, Phone: deref(l.DriverPhone),
			Lat: l.Latitude, Lng: l.Longitude, SpeedKPH: numericOr(l.SpeedKph), Battery: l.BatteryLevel,
			At: l.RecordedAt.Time, LastSync: timePtr(l.LastSyncAt), Paused: deref(l.TrackingPaused), PowerSaving: l.PowerSaving,
			State: ConnectionState(last, now), Region: regionAt(l.Latitude, l.Longitude),
		})
	}
	return pins, nil
}

// PinsByDriver finds a driver's pin by their ID.
func PinsByDriver(pins []DriverPin) map[string]*DriverPin {
	out := make(map[string]*DriverPin, len(pins))
	for i := range pins {
		out[pins[i].ID] = &pins[i]
	}
	return out
}

// Map returns driver positions from the last week and active shipments.
func (s *TrackingService) Map(ctx context.Context, tenantID pgtype.UUID) (*MapData, error) {
	drivers, err := s.Drivers(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	m := &MapData{Drivers: drivers, Shipments: []ShipmentPin{}}
	at := PinsByDriver(drivers)
	ships, err := s.q.ListActiveShipmentsForMap(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, sh := range ships {
		pin := ShipmentPin{
			ID: sh.ID.String(), TrackingNumber: sh.TrackingNumber, Status: sh.Status, StatusLabel: model.StatusLabel(sh.Status),
			Priority: sh.Priority, Customer: sh.CustomerName,
			Origin: deref(sh.OriginCity), OriginLat: sh.OriginLat, OriginLng: sh.OriginLng,
			Destination: deref(sh.DestinationCity), Lat: sh.DestinationLat, Lng: sh.DestinationLng,
			ETA: timePtr(sh.EstimatedDelivery), DriverID: uuidString(sh.DriverID), DriverName: deref(sh.DriverName),
			Regions: []string{},
		}
		pin.Progress = Progress(shipments.Shipment{
			Status: sh.Status, OriginLat: sh.OriginLat, OriginLng: sh.OriginLng, DestinationLat: sh.DestinationLat, DestinationLng: sh.DestinationLng,
		}, at[pin.DriverID])
		for _, end := range [][2]*float64{{sh.OriginLat, sh.OriginLng}, {sh.DestinationLat, sh.DestinationLng}} {
			if end[0] == nil || end[1] == nil {
				continue
			}
			if r := regionAt(*end[0], *end[1]); r != "" && !slices.Contains(pin.Regions, r) {
				pin.Regions = append(pin.Regions, r)
			}
		}
		m.Shipments = append(m.Shipments, pin)
	}
	return m, nil
}

// regionAt names the region of the known town nearest a point, or nothing
// when no town is within 150 km: a point that far out is in no region the
// map filter offers.
func regionAt(lat, lng float64) string {
	p, d := geo.Nearest(lat, lng)
	if d > 150000 {
		return ""
	}
	return p.Region
}

// Ping is one GPS fix from a driver's device.
type Ping struct {
	ClientID   string      `json:"client_id"`
	ShipmentID pgtype.UUID `json:"shipment_id"`
	Lat        float64     `json:"lat"`
	Lng        float64     `json:"lng"`
	Accuracy   *float64    `json:"accuracy,omitempty"`
	Speed      *float64    `json:"speed,omitempty"`
	Heading    *float64    `json:"heading,omitempty"`
	Battery    *int        `json:"battery,omitempty"`
	RecordedAt time.Time   `json:"recorded_at"`
}

// PositionBatch is a driver's checked GPS fixes from one sync, as the
// tracking workers take them from RabbitMQ (tracking.positions).
type PositionBatch struct {
	TenantID   pgtype.UUID `json:"tenant_id"`
	DriverID   pgtype.UUID `json:"driver_id"`
	DriverName string      `json:"driver_name"`
	DeviceID   string      `json:"device_id"`
	Pings      []Ping      `json:"pings"`
}

// trackingBatch is how many fixes go to the database in one statement, and
// about how many a tracking worker writes in one transaction.
const trackingBatch = 5000

// record takes a batch of fixes from a driver, discarding ones that cannot
// be real. With RabbitMQ the rest go to the tracking workers, and are
// counted as stored once RabbitMQ holds them; without it, or when it can't
// take them, they are stored at once. allowed is the set of shipments the
// driver may attribute positions to.
func (s *TrackingService) record(ctx context.Context, a Actor, deviceID string, pings []Ping, allowed map[pgtype.UUID]bool) (stored int, rejected []string) {
	now := s.now()
	valid := make([]Ping, 0, len(pings))
	for _, p := range pings {
		switch {
		case !allowed[p.ShipmentID],
			math.IsNaN(p.Lat) || math.IsNaN(p.Lng) || !geo.InServiceArea(p.Lat, p.Lng),
			p.Accuracy != nil && *p.Accuracy > 5000,
			p.RecordedAt.After(now.Add(time.Minute)),
			p.RecordedAt.Before(now.Add(-30 * 24 * time.Hour)):
			rejected = append(rejected, p.ClientID)
			continue
		}
		if p.Battery != nil && (*p.Battery < 0 || *p.Battery > 100) {
			p.Battery = nil
		}
		if p.Speed != nil && (*p.Speed < 0 || *p.Speed >= 200) {
			p.Speed = nil
		}
		if p.Heading != nil && (*p.Heading < 0 || *p.Heading >= 360) {
			p.Heading = nil
		}
		valid = append(valid, p)
	}
	if len(valid) == 0 {
		return 0, rejected
	}
	b := PositionBatch{TenantID: a.TenantID, DriverID: a.UserID, DriverName: a.Name, DeviceID: deviceID, Pings: valid}
	if s.positions != nil {
		err := s.positions.Enqueue(ctx, b)
		if err == nil {
			metrics.PositionsQueued.WithLabelValues("queue").Add(float64(len(valid)))
			return len(valid), rejected
		}
		// Stored here instead: slower, but nothing waits on RabbitMQ.
		s.log.WarnContext(ctx, "queue gps fixes; storing them directly",
			logger.Err(err), slog.Int("fixes", len(valid)))
	}
	metrics.PositionsQueued.WithLabelValues("direct").Add(float64(len(valid)))
	// The phone keeps what it wasn't told was stored, and sends it again.
	if err := s.store(ctx, []PositionBatch{b}); err != nil {
		s.log.ErrorContext(ctx, "store gps fixes", logger.Err(err), slog.Int("fixes", len(valid)))
		return 0, rejected
	}
	return len(valid), rejected
}

// StorePositions writes the syncs a tracking worker took from RabbitMQ, many
// phones' in one transaction, and says of each whether it was stored. One
// that failed is to be tried again: fixes stored already are skipped then,
// by their client IDs.
func (s *TrackingService) StorePositions(ctx context.Context, syncs []PositionBatch) []error {
	errs := make([]error, len(syncs))
	for start := 0; start < len(syncs); {
		end, fixes := start, 0
		for end < len(syncs) && (end == start || fixes+len(syncs[end].Pings) <= trackingBatch) {
			fixes += len(syncs[end].Pings)
			end++
		}
		s.storeAll(ctx, syncs[start:end], errs[start:end])
		start = end
	}
	return errs
}

// storeAll stores syncs together. When a row among them can't be written (its
// load was deleted a moment ago, say), it halves them until that sync fails
// alone and the others are in. When the database is what fails, they all do.
func (s *TrackingService) storeAll(ctx context.Context, syncs []PositionBatch, errs []error) {
	err := s.store(ctx, syncs)
	if err == nil {
		return
	}
	if len(syncs) == 1 || !isDataError(err) {
		for i := range errs {
			errs[i] = err
		}
		return
	}
	half := len(syncs) / 2
	s.storeAll(ctx, syncs[:half], errs[:half])
	s.storeAll(ctx, syncs[half:], errs[half:])
}

// isDataError says whether Postgres refused what it was given (a value or a
// constraint, SQLSTATE classes 22 and 23), which the rest of a batch isn't
// to blame for.
func isDataError(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "22") || strings.HasPrefix(pg.Code, "23"))
}

// pingIDs is the namespace of the IDs made for fixes whose own isn't a UUID.
var pingIDs = uuid.MustParse("5b0c8f6e-3f5a-4c39-9a57-6c1d0e2f7a41")

// id is the ID the phone gave the fix, a UUID from both apps. Any other
// makes one, always the same; so does the place, for a fix with none.
func (p *Ping) id() pgtype.UUID {
	id, err := uuid.Parse(p.ClientID)
	if err != nil {
		name := p.ClientID
		if name == "" {
			name = fmt.Sprintf("%f,%f", p.Lat, p.Lng)
		}
		id = uuid.NewSHA1(pingIDs, []byte(name))
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

// orNone is a number for the batch inserts, which read -1 as "none".
func orNone(v *float64) float64 {
	if v == nil {
		return -1
	}
	return *v
}

func batteryOrNone(v *int) int32 {
	if v == nil {
		return -1
	}
	return int32(*v) // a percentage, checked in record
}

// store writes syncs' fixes in one transaction, keeps the newest of each
// driver as their position, and has the dashboards told of those that moved.
func (s *TrackingService) store(ctx context.Context, syncs []PositionBatch) error {
	trucks := map[pgtype.UUID]*truck{}
	for i := range syncs {
		b := &syncs[i]
		t := trucks[b.DriverID]
		if t == nil {
			t = &truck{tenantID: b.TenantID, name: b.DriverName}
			trucks[b.DriverID] = t
		}
		for j := range b.Pings {
			t.fixes = append(t.fixes, &b.Pings[j])
		}
	}
	var moved []pgtype.UUID
	err := s.tx(ctx, func(q *db.Queries, _ *afterCommit) error {
		if err := insertFixes(ctx, q, syncs); err != nil {
			return err
		}
		known, err := q.LockDriverPositions(ctx, slices.Collect(maps.Keys(trucks)))
		if err != nil {
			return err
		}
		for _, k := range known {
			trucks[k.DriverID].stands(k.StandingLat, k.StandingLng, k.StandingSince.Time, k.RecordedAt.Time)
		}
		var pos db.SetDriverPositionsParams
		for driver, t := range trucks {
			newest := t.follow()
			if newest == nil {
				continue
			}
			pos.DriverIds = append(pos.DriverIds, driver)
			pos.TenantIds = append(pos.TenantIds, t.tenantID)
			pos.Longitudes = append(pos.Longitudes, newest.Lng)
			pos.Latitudes = append(pos.Latitudes, newest.Lat)
			pos.Speeds = append(pos.Speeds, orNone(newest.Speed))
			pos.Batteries = append(pos.Batteries, batteryOrNone(newest.Battery))
			pos.Recorded = append(pos.Recorded, toTimestamp(newest.RecordedAt))
			pos.StandingLngs = append(pos.StandingLngs, t.lng)
			pos.StandingLats = append(pos.StandingLats, t.lat)
			pos.StandingSince = append(pos.StandingSince, toTimestamp(t.since))
		}
		if len(pos.DriverIds) == 0 {
			return nil
		}
		moved, err = q.SetDriverPositions(ctx, pos)
		return err
	})
	if err != nil {
		return err
	}
	for _, driver := range moved {
		t := trucks[driver]
		newest := t.fixes[len(t.fixes)-1]
		s.moved.add(t.tenantID, LivePosition{
			DriverID: driver.String(), Name: t.name, Lat: newest.Lat, Lng: newest.Lng,
			At: newest.RecordedAt, SpeedKPH: newest.Speed, Battery: newest.Battery,
		})
	}
	return nil
}

// insertFixes writes every fix of the syncs, trackingBatch to a statement.
func insertFixes(ctx context.Context, q *db.Queries, syncs []PositionBatch) error {
	var rows db.CreateTrackingEventsParams
	flush := func() error {
		if len(rows.ClientIds) == 0 {
			return nil
		}
		err := q.CreateTrackingEvents(ctx, rows)
		rows = db.CreateTrackingEventsParams{}
		return err
	}
	for _, b := range syncs {
		for _, p := range b.Pings {
			rows.TenantIds = append(rows.TenantIds, b.TenantID)
			rows.DriverIds = append(rows.DriverIds, b.DriverID)
			rows.ShipmentIds = append(rows.ShipmentIds, p.ShipmentID)
			rows.Longitudes = append(rows.Longitudes, p.Lng)
			rows.Latitudes = append(rows.Latitudes, p.Lat)
			rows.Accuracies = append(rows.Accuracies, float32(orNone(p.Accuracy)))
			rows.Speeds = append(rows.Speeds, float32(orNone(p.Speed)))
			rows.Headings = append(rows.Headings, float32(orNone(p.Heading)))
			rows.Batteries = append(rows.Batteries, int16(batteryOrNone(p.Battery)))
			rows.Recorded = append(rows.Recorded, toTimestamp(p.RecordedAt))
			rows.ClientIds = append(rows.ClientIds, p.id())
			if len(rows.ClientIds) == trackingBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

// stopRadius is how far a truck may be from where it stopped and still be
// standing there, in metres: a yard's length, and a phone's error.
const stopRadius = 300

// truck follows a driver's fixes to where they are now and since when they
// have been standing there, which is what the check for long stops reads.
type truck struct {
	tenantID pgtype.UUID
	name     string
	fixes    []*Ping // in order of time, once followed

	lat, lng float64   // where it stands
	since    time.Time // since when; zero when it has never been seen
	last     time.Time // the newest fix counted
}

// stands is what is known of the truck already.
func (t *truck) stands(lat, lng float64, since, last time.Time) {
	t.lat, t.lng, t.since, t.last = lat, lng, since, last
}

// follow counts the fixes newer than those counted before, and returns the
// newest; nil if there is none.
func (t *truck) follow() *Ping {
	slices.SortStableFunc(t.fixes, func(a, b *Ping) int { return a.RecordedAt.Compare(b.RecordedAt) })
	var newest *Ping
	for _, f := range t.fixes {
		if !f.RecordedAt.After(t.last) {
			continue
		}
		if t.since.IsZero() || geo.DistanceMeters(t.lat, t.lng, f.Lat, f.Lng) > stopRadius {
			t.lat, t.lng, t.since = f.Lat, f.Lng, f.RecordedAt
		}
		t.last, newest = f.RecordedAt, f
	}
	return newest
}

// Progress is how far along its route a load is, in percent, for the
// progress bars: the share of the straight line from origin to destination
// that the driver's last position has covered. A load that has arrived is
// at 100. It is nil when it can't be told: the load isn't under way, an end
// has no coordinates, or the driver has sent no position.
func Progress(sh shipments.Shipment, pos *DriverPin) *int {
	full := 100
	switch sh.Status {
	case model.StatusArrived, model.StatusDelivered:
		return &full
	case model.StatusInTransit, model.StatusDelayed, model.StatusIssue:
	default:
		return nil
	}
	if pos == nil || sh.OriginLat == nil || sh.OriginLng == nil || sh.DestinationLat == nil || sh.DestinationLng == nil {
		return nil
	}
	whole := geo.DistanceMeters(*sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng)
	if whole < 1000 {
		return nil
	}
	left := geo.DistanceMeters(pos.Lat, pos.Lng, *sh.DestinationLat, *sh.DestinationLng)
	// Short of arriving, a load is never shown as done, nor as not started.
	p := int(math.Round(100 * (1 - left/whole)))
	p = max(1, min(p, 99))
	return &p
}
