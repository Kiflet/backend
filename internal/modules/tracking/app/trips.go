package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/modules/tracking/store"
	"github.com/kiflet/backend/internal/platform/database"
)

const (
	// trailMost is how many positions a load's page draws, the newest of its trip:
	// about a day and a half of driving at one a minute.
	trailMost = 2000
	// everyMost is how many a file of them all has.
	everyMost = 200_000
)

// readDB is database.Pool, as the trips are read.
type readDB interface {
	database.Conn
	FromCopy(ctx context.Context, read func(ctx context.Context) error) error
}

// Trips are the roads that loads were driven (FR-030).
type Trips struct {
	db  readDB
	now func() time.Time
}

// NewTrips makes Trips.
func NewTrips(db readDB, now func() time.Time) *Trips { return &Trips{db: db, now: now} }

// Trail is where a load's truck was, as its page draws it: the newest positions, oldest
// first, and whether older ones were left out.
func (t *Trips) Trail(ctx context.Context, load shipments.Shipment) (trail []domain.Position, capped bool, err error) {
	trail, err = t.positions(ctx, load, trailMost)
	return trail, len(trail) == trailMost, err
}

// Every is each position of a load's trip, oldest first, for a file of them (AC-030.7):
// from the copy of the database, when there is one.
func (t *Trips) Every(ctx context.Context, load shipments.Shipment) (trail []domain.Position, err error) {
	err = t.db.FromCopy(ctx, func(ctx context.Context) error {
		trail, err = t.positions(ctx, load, everyMost)
		return err
	})
	return trail, err
}

// LastSeen is where a load's truck was last seen on its trip, for its page; nil for
// never.
func (t *Trips) LastSeen(ctx context.Context, load shipments.Shipment) (*shipments.Seen, error) {
	trail, err := t.positions(ctx, load, 1)
	if err != nil || len(trail) == 0 {
		return nil, err
	}
	last := trail[0]
	seen := shipments.Seen{Lat: last.Lat, Lng: last.Lng, Battery: last.Battery, At: last.At}
	if last.Speed != nil {
		// Kept as a float32, whose digits past the second mean nothing.
		seen.SpeedKPH = new(math.Round(*last.Speed*100) / 100)
	}
	return &seen, nil
}

// LastFix is where a load on the road was last seen, for its tracking page; nil for
// never. It reads the newest position kept of the driver, not the whole trip.
func (t *Trips) LastFix(ctx context.Context, load shipments.Shipment) (*shipments.Seen, error) {
	row, err := store.New(t.db).GetLatestShipmentPosition(ctx, store.GetLatestShipmentPositionParams{
		TenantID: load.TenantID, ShipmentID: load.ID, DriverID: load.DriverID,
		WindowStart: domain.TripOf(load, t.now()).From,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is never
	}
	if err != nil {
		return nil, fmt.Errorf("where a load is: %w", err)
	}
	return &shipments.Seen{Lat: row.Latitude, Lng: row.Longitude, At: row.RecordedAt}, nil
}

// positions are the newest of a load's trip, oldest first.
func (t *Trips) positions(ctx context.Context, load shipments.Shipment, most int32) ([]domain.Position, error) {
	trip := domain.TripOf(load, t.now())
	rows, err := store.New(t.db).ListShipmentRoute(ctx, store.ListShipmentRouteParams{
		TenantID: load.TenantID, ShipmentID: load.ID, DriverID: load.DriverID,
		NotBefore: trip.NotBefore, WindowStart: trip.From, WindowEnd: trip.Until, MaxPoints: most,
	})
	if err != nil {
		return nil, fmt.Errorf("the positions of a trip: %w", err)
	}
	trail := make([]domain.Position, len(rows))
	for i, r := range rows {
		trail[i] = domain.Position{
			Lat: r.Latitude, Lng: r.Longitude, At: r.RecordedAt,
			Accuracy: floatOf(r.AccuracyMeters), Speed: floatOf(r.SpeedKph), Battery: intOf(r.BatteryLevel),
		}
	}
	return trail, nil
}

func floatOf(v *float32) *float64 {
	if v == nil {
		return nil
	}
	return new(float64(*v))
}

func intOf[T int16 | int32](v *T) *int {
	if v == nil {
		return nil
	}
	return new(int(*v))
}
