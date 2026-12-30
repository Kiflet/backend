// Package app is the tracking module's use cases, which tracking.go lists.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/modules/tracking/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

// Queue hands drivers' fixes to the tracking workers through RabbitMQ. An error means
// that it may not hold them.
type Queue interface {
	Enqueue(ctx context.Context, b tracking.Batch) error
}

// txDB is database.Pool, as Positions writes to it.
type txDB interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// Positions takes in where the drivers' phones say they are (FR-019, FR-026).
type Positions struct {
	db    txDB
	queue Queue
	live  *Live
	now   func() time.Time
	log   *slog.Logger
}

// PositionsDeps are what Positions needs of the rest of the app.
type PositionsDeps struct {
	DB txDB
	// Queue is nil when the app works without RabbitMQ.
	Queue Queue
	Live  *Live
	Now   func() time.Time
	Log   *slog.Logger
}

// NewPositions makes Positions.
func NewPositions(d PositionsDeps) *Positions {
	return &Positions{db: d.DB, queue: d.Queue, live: d.Live, now: d.Now, log: d.Log}
}

// Sent is what a phone sends of where it has been.
type Sent struct {
	DeviceID string
	Fixes    []tracking.Fix
	// Carried are the loads that the driver has or had, whose positions are theirs to
	// send.
	Carried map[uuid.UUID]bool
}

// Take takes in a driver's fixes and says how many it did, passing over those that
// can't be real. With RabbitMQ they go to the tracking workers, and are counted once
// it holds them; without it, or when it can't take them, they are stored at once. The
// phone keeps what it wasn't told was taken, and sends it again.
func (p *Positions) Take(ctx context.Context, by identity.Actor, sent Sent) int {
	b := tracking.Batch{TenantID: by.TenantID, DriverID: by.UserID, DriverName: by.Name, DeviceID: sent.DeviceID}
	now := p.now()
	for _, f := range sent.Fixes {
		if checked, ok := f.Checked(now); ok && sent.Carried[f.ShipmentID] {
			b.Fixes = append(b.Fixes, checked)
		}
	}
	taken := len(b.Fixes)
	if taken == 0 {
		return 0
	}
	if p.queue != nil {
		err := p.queue.Enqueue(ctx, b)
		if err == nil {
			metrics.PositionsQueued.WithLabelValues("queue").Add(float64(taken))
			return taken
		}
		// Stored here instead: slower, but nothing waits on RabbitMQ.
		p.log.WarnContext(ctx, "queue gps fixes; storing them directly", logger.Err(err), slog.Int("fixes", taken))
	}
	metrics.PositionsQueued.WithLabelValues("direct").Add(float64(taken))
	if err := p.write(ctx, []tracking.Batch{b}); err != nil {
		p.log.ErrorContext(ctx, "store gps fixes", logger.Err(err), slog.Int("fixes", taken))
		return 0
	}
	return taken
}

// batchFixes is how many fixes go to the database in one statement, and about how many
// a tracking worker writes in one transaction.
const batchFixes = 5000

// Store writes the batches that a tracking worker took from RabbitMQ, many phones' in
// one transaction, and says of each whether it is in. One that failed is to be tried
// again: fixes stored already are passed over then, by their IDs.
func (p *Positions) Store(ctx context.Context, batches []tracking.Batch) []error {
	errs := make([]error, len(batches))
	for start := 0; start < len(batches); {
		end, fixes := start, 0
		for end < len(batches) && (end == start || fixes+len(batches[end].Fixes) <= batchFixes) {
			fixes += len(batches[end].Fixes)
			end++
		}
		p.writeAll(ctx, batches[start:end], errs[start:end])
		start = end
	}
	return errs
}

// writeAll writes batches together. When a row among them can't be written (its load
// was deleted a moment ago, say), it halves them until that batch fails alone and the
// others are in. When the database is what fails, they all do.
func (p *Positions) writeAll(ctx context.Context, batches []tracking.Batch, errs []error) {
	err := p.write(ctx, batches)
	if err == nil {
		return
	}
	if len(batches) == 1 || !isDataError(err) {
		for i := range errs {
			errs[i] = err
		}
		return
	}
	half := len(batches) / 2
	p.writeAll(ctx, batches[:half], errs[:half])
	p.writeAll(ctx, batches[half:], errs[half:])
}

// isDataError says whether Postgres refused what it was given (a value or a constraint,
// SQLSTATE classes 22 and 23), which the rest of a batch isn't to blame for.
func isDataError(err error) bool {
	refused, ok := errors.AsType[*pgconn.PgError](err)
	return ok && (strings.HasPrefix(refused.Code, "22") || strings.HasPrefix(refused.Code, "23"))
}

// truck is a driver's fixes in a transaction, and where they stand.
type truck struct {
	company  uuid.UUID
	name     string
	fixes    []tracking.Fix
	standing domain.Standing
}

// write writes the fixes of batches in one transaction, keeps the newest of each driver
// as their position, and has the dashboards told of those who moved.
func (p *Positions) write(ctx context.Context, batches []tracking.Batch) error {
	trucks := map[uuid.UUID]*truck{}
	for _, b := range batches {
		t := trucks[b.DriverID]
		if t == nil {
			t = &truck{company: b.TenantID, name: b.DriverName}
			trucks[b.DriverID] = t
		}
		t.fixes = append(t.fixes, b.Fixes...)
	}
	return p.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		if err := insertFixes(ctx, q, batches); err != nil {
			return err
		}
		known, err := q.LockDriverPositions(ctx, slices.Collect(maps.Keys(trucks)))
		if err != nil {
			return fmt.Errorf("where the drivers were: %w", err)
		}
		for _, k := range known {
			trucks[k.DriverID].standing = domain.Standing{
				Lat: k.StandingLat, Lng: k.StandingLng, Since: k.StandingSince, Counted: k.RecordedAt,
			}
		}
		return p.move(ctx, tx, q, trucks)
	})
}

// move keeps where each truck is now, for those with a fix newer than their last.
func (p *Positions) move(ctx context.Context, tx *database.Tx, q *store.Queries, trucks map[uuid.UUID]*truck) error {
	var rows store.SetDriverPositionsParams
	newest := map[uuid.UUID]*tracking.Fix{}
	for driver, t := range trucks {
		last := t.standing.Follow(t.fixes)
		if last == nil {
			continue
		}
		newest[driver] = last
		rows.DriverIds = append(rows.DriverIds, driver)
		rows.TenantIds = append(rows.TenantIds, t.company)
		rows.Longitudes = append(rows.Longitudes, last.Lng)
		rows.Latitudes = append(rows.Latitudes, last.Lat)
		rows.Speeds = append(rows.Speeds, orNone(last.Speed))
		rows.Batteries = append(rows.Batteries, int32(orNone(last.Battery)))
		rows.Recorded = append(rows.Recorded, last.RecordedAt)
		rows.StandingLngs = append(rows.StandingLngs, t.standing.Lng)
		rows.StandingLats = append(rows.StandingLats, t.standing.Lat)
		rows.StandingSince = append(rows.StandingSince, t.standing.Since)
	}
	if len(newest) == 0 {
		return nil
	}
	moved, err := q.SetDriverPositions(ctx, rows)
	if err != nil {
		return fmt.Errorf("where the drivers are: %w", err)
	}
	tx.AfterCommit(func() {
		for _, driver := range moved {
			p.live.moved(trucks[driver].company, Truck{
				DriverID: driver, Name: trucks[driver].name, Lat: newest[driver].Lat, Lng: newest[driver].Lng,
				At: newest[driver].RecordedAt, SpeedKPH: newest[driver].Speed, Battery: newest[driver].Battery,
			})
		}
	})
	return nil
}

// insertFixes writes every fix of the batches, batchFixes to a statement.
func insertFixes(ctx context.Context, q *store.Queries, batches []tracking.Batch) error {
	var rows store.CreateTrackingEventsParams
	flush := func() error {
		if len(rows.ClientIds) == 0 {
			return nil
		}
		err := q.CreateTrackingEvents(ctx, rows)
		rows = store.CreateTrackingEventsParams{}
		if err != nil {
			return fmt.Errorf("insert positions: %w", err)
		}
		return nil
	}
	for _, b := range batches {
		for _, f := range b.Fixes {
			rows.TenantIds = append(rows.TenantIds, b.TenantID)
			rows.DriverIds = append(rows.DriverIds, b.DriverID)
			rows.ShipmentIds = append(rows.ShipmentIds, f.ShipmentID)
			rows.Longitudes = append(rows.Longitudes, f.Lng)
			rows.Latitudes = append(rows.Latitudes, f.Lat)
			rows.Accuracies = append(rows.Accuracies, float32(orNone(f.Accuracy)))
			rows.Speeds = append(rows.Speeds, float32(orNone(f.Speed)))
			rows.Headings = append(rows.Headings, float32(orNone(f.Heading)))
			rows.Batteries = append(rows.Batteries, int16(orNone(f.Battery)))
			rows.Recorded = append(rows.Recorded, f.RecordedAt)
			rows.ClientIds = append(rows.ClientIds, f.ID())
			if len(rows.ClientIds) == batchFixes {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

// orNone is a number for the inserts, whose arrays can't hold NULL: -1 is none.
func orNone[T int | float64](v *T) T {
	if v == nil {
		return -1
	}
	return *v
}
