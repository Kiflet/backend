package app

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
)

// readDB is database.Pool, as the lists read it.
type readDB interface {
	database.Conn
	FromCopy(ctx context.Context, read func(ctx context.Context) error) error
}

// fleetNames names a company's drivers and vehicles (fleet/app.Fleet).
type fleetNames interface {
	Names(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (fleet.Names, error)
}

// Board is the list of a company's loads, which the office works from (FR-031).
type Board struct {
	db    readDB
	loads Service
	fleet fleetNames
	today func() time.Time
}

// BoardDeps are what Board needs of the rest of the app.
type BoardDeps struct {
	DB    readDB
	Loads Service
	Fleet fleetNames
	// Today is the time where the companies are.
	Today func() time.Time
}

// NewBoard makes it.
func NewBoard(d BoardDeps) *Board {
	return &Board{db: d.DB, loads: d.Loads, fleet: d.Fleet, today: d.Today}
}

// Filter narrows a list of loads. What is zero in it doesn't.
type Filter struct {
	Statuses            []string
	DriverID, VehicleID uuid.UUID
	Priority            string
	// From is when the first were booked, and Until when no more were.
	From, Until *time.Time
	// Origin and Destination are a town, or part of an address.
	Origin, Destination string
	// Search is part of a tracking number, or of the name or the phone number of
	// a customer, a receiver or a driver.
	Search string
	// Sort is one of domain.Sorts; any other is domain.NewestFirst.
	Sort string
}

// Listed is a load as a list has it.
type Listed struct {
	shipments.Shipment
	// Driver and Plate are empty for a load without them.
	Driver, Plate string
	// DriverSyncedAt is when the driver's phone last synced; nil for one that
	// never did.
	DriverSyncedAt *time.Time
}

// List is one page of the loads that a filter finds, and how many it finds.
func (b *Board) List(ctx context.Context, tenantID uuid.UUID, f Filter, page, length int) ([]Listed, int, error) {
	asked := f.params(tenantID)
	asked.RowLimit, asked.RowOffset = database.Page(page, length)
	found, err := b.list(ctx, asked)
	if err != nil {
		return nil, 0, err
	}
	total, err := store.New(b.db).CountShipments(ctx, store.CountShipmentsParams{
		TenantID: asked.TenantID, Statuses: asked.Statuses, DriverID: asked.DriverID, VehicleID: asked.VehicleID,
		Priority: asked.Priority, DateFrom: asked.DateFrom, DateTo: asked.DateTo, Origin: asked.Origin,
		Destination: asked.Destination, Query: asked.Query,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("count the loads: %w", err)
	}
	return found, int(total), nil
}

// filePage is how many loads a file of them all is read at a time. Each page
// sorts them all again, so it is large.
const filePage = 5000

// Every is each load that a filter finds, in its order, for a file of them: from
// the copy of the database, when there is one. An error is the last it gives.
func (b *Board) Every(ctx context.Context, tenantID uuid.UUID, f Filter) iter.Seq2[Listed, error] {
	return func(yield func(Listed, error) bool) {
		asked := f.params(tenantID)
		asked.RowLimit = filePage
		for {
			var found []Listed
			err := b.db.FromCopy(ctx, func(ctx context.Context) (err error) {
				found, err = b.list(ctx, asked)
				return err
			})
			if err != nil {
				yield(Listed{}, err)
				return
			}
			for _, l := range found {
				if !yield(l, nil) {
					return
				}
			}
			if len(found) < filePage {
				return
			}
			asked.RowOffset += filePage
		}
	}
}

func (b *Board) list(ctx context.Context, asked store.ListShipmentsParams) ([]Listed, error) {
	rows, err := store.New(b.db).ListShipments(ctx, asked)
	if err != nil {
		return nil, fmt.Errorf("list the loads: %w", err)
	}
	found := make([]Listed, len(rows))
	for i, r := range rows {
		found[i] = Listed{
			Shipment: r.Shipment, Driver: database.OrZero(r.DriverName), Plate: database.OrZero(r.VehiclePlate),
			DriverSyncedAt: r.DriverLastSync,
		}
	}
	return found, nil
}

// params are the filter as the queries take it.
func (f Filter) params(tenantID uuid.UUID) store.ListShipmentsParams {
	sort := f.Sort
	if !slices.Contains(domain.Sorts, sort) {
		sort = domain.NewestFirst
	}
	var priority *string
	if slices.Contains(domain.Priorities, f.Priority) {
		priority = &f.Priority
	}
	// Phone numbers are kept as 09…, and one typed as +251… finds them too.
	search := strings.TrimSpace(f.Search)
	if local, err := phone.Normalize(search); err == nil {
		search = local
	}
	return store.ListShipmentsParams{
		TenantID:    tenantID,
		Statuses:    append([]string{}, f.Statuses...),
		DriverID:    database.OrNull(f.DriverID),
		VehicleID:   database.OrNull(f.VehicleID),
		Priority:    priority,
		DateFrom:    f.From,
		DateTo:      f.Until,
		Origin:      database.OrNull(strings.TrimSpace(f.Origin)),
		Destination: database.OrNull(strings.TrimSpace(f.Destination)),
		Query:       database.OrNull(database.EscapeLike(search)),
		Sort:        sort,
	}
}

// Counts are how many of a company's loads are in each status.
func (b *Board) Counts(ctx context.Context, tenantID uuid.UUID) (map[string]int, error) {
	rows, err := b.loads.CountByStatus(ctx, b.db, tenantID)
	if err != nil {
		return nil, fmt.Errorf("count the loads in each status: %w", err)
	}
	counts := make(map[string]int, len(rows))
	for _, r := range rows {
		counts[r.Status] = int(r.Total)
	}
	return counts, nil
}

// Names are the drivers and the vehicles to look for a company's loads by.
func (b *Board) Names(ctx context.Context, tenantID uuid.UUID) (fleet.Names, error) {
	return b.fleet.Names(ctx, b.db, tenantID)
}
