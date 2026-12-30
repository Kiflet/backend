package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// carriers are the drivers and vehicles of a company (fleet/app.Fleet).
type carriers interface {
	Vehicle(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (fleet.Vehicle, error)
	DriverNames(ctx context.Context, conn database.Conn, tenantID uuid.UUID) ([]fleet.DriverName, error)
}

// deliveries are the proofs of a load's delivery: the accepted one first, then
// those held for review or dismissed (the proof module's).
type deliveries interface {
	Deliveries(ctx context.Context, tenantID, load uuid.UUID) ([]proof.Delivery, error)
}

// trail is where loads have been (tracking's).
type trail interface {
	// LastSeen is where a load's truck was last seen on its trip; nil for never.
	LastSeen(ctx context.Context, sh shipments.Shipment) (*shipments.Seen, error)
}

// Page is a load's own page, gathered from the modules that have a part in it.
type Page struct {
	db         database.Conn
	companies  companies
	people     people
	phones     phones
	fleet      carriers
	papers     *Papers
	deliveries deliveries
	trail      trail
}

// PageDeps are what Page needs of the rest of the app.
type PageDeps struct {
	DB         database.Conn
	Companies  companies
	People     people
	Phones     phones
	Fleet      carriers
	Papers     *Papers
	Deliveries deliveries
	Trail      trail
}

// NewPage makes Page.
func NewPage(d PageDeps) *Page {
	return &Page{
		db: d.DB, companies: d.Companies, people: d.People, phones: d.Phones,
		fleet: d.Fleet, papers: d.Papers, deliveries: d.Deliveries, trail: d.Trail,
	}
}

// Whole is all of a load that its page shows.
type Whole struct {
	shipments.Shipment
	Carrier
	// History is what happened to it, oldest first.
	History []shipments.Event
	// Seen is where its truck was last seen on the trip; nil for never.
	Seen *shipments.Seen
	// Proof is that of its delivery, and ToReview those held for review or
	// dismissed.
	Proof    *proof.Delivery
	ToReview []proof.Delivery
	// Documents are how many it has, and Charged what its customer is charged: nil
	// without a charge.
	Documents int
	Charged   *int64
}

// Carrier is who and what carries a load; nil for what it wasn't given.
type Carrier struct {
	Driver  *Driver
	Vehicle *fleet.Vehicle
}

// Driver is who carries a load.
type Driver struct {
	ID    uuid.UUID
	Name  string
	Phone *string
	// SyncedAt is when their app was last heard from; nil for never.
	SyncedAt *time.Time
}

// Whole is all of a load.
func (p *Page) Whole(ctx context.Context, sh shipments.Shipment) (Whole, error) {
	whole := Whole{Shipment: sh}
	var err error
	if whole.Carrier, err = p.carrier(ctx, sh); err != nil {
		return Whole{}, err
	}
	if whole.History, err = p.History(ctx, sh); err != nil {
		return Whole{}, err
	}
	if whole.Seen, err = p.LastSeen(ctx, sh); err != nil {
		return Whole{}, err
	}
	proofs, err := p.deliveries.Deliveries(ctx, sh.TenantID, sh.ID)
	if err != nil {
		return Whole{}, fmt.Errorf("the proofs of a load's delivery: %w", err)
	}
	if len(proofs) > 0 && proofs[0].State == proof.Accepted {
		whole.Proof, proofs = &proofs[0], proofs[1:]
	}
	whole.ToReview = proofs
	documents, err := p.papers.Documents(ctx, sh.TenantID, sh.ID)
	if err != nil {
		return Whole{}, err
	}
	whole.Documents = len(documents)
	charges, total, err := p.papers.Charges(ctx, sh.TenantID, sh.ID)
	if err != nil {
		return Whole{}, err
	}
	if len(charges) > 0 {
		whole.Charged = &total
	}
	return whole, nil
}

// Waybill is what the paper that goes with a load says, beside the load.
type Waybill struct {
	Carrier
	Company tenancy.Company
}

// Waybill is what the paper that goes with a load says.
func (p *Page) Waybill(ctx context.Context, sh shipments.Shipment) (Waybill, error) {
	carrier, err := p.carrier(ctx, sh)
	if err != nil {
		return Waybill{}, err
	}
	company, err := p.companies.Get(ctx, p.db, sh.TenantID)
	if err != nil {
		return Waybill{}, fmt.Errorf("the company on a waybill: %w", err)
	}
	return Waybill{Carrier: carrier, Company: company}, nil
}

// carrier is who and what carries a load. One that is no longer there is as if it
// wasn't given.
func (p *Page) carrier(ctx context.Context, sh shipments.Shipment) (Carrier, error) {
	var carrier Carrier
	if sh.DriverID != nil {
		driver, err := p.driver(ctx, sh.TenantID, *sh.DriverID)
		if err != nil {
			return Carrier{}, err
		}
		carrier.Driver = driver
	}
	if sh.VehicleID != nil {
		vehicle, err := p.fleet.Vehicle(ctx, p.db, sh.TenantID, *sh.VehicleID)
		switch {
		case err == nil:
			carrier.Vehicle = &vehicle
		case !errors.Is(err, fleet.ErrNoVehicle):
			return Carrier{}, fmt.Errorf("a load's vehicle: %w", err)
		}
	}
	return carrier, nil
}

func (p *Page) driver(ctx context.Context, tenantID, id uuid.UUID) (*Driver, error) {
	person, err := p.people.Get(ctx, p.db, tenantID, id)
	if errors.Is(err, identity.ErrNoUser) {
		return nil, nil //nolint:nilnil // Carrier has no driver then
	}
	if err != nil {
		return nil, fmt.Errorf("a load's driver: %w", err)
	}
	synced, err := p.phones.LastSync(ctx, p.db, id)
	if err != nil {
		return nil, err
	}
	return &Driver{ID: id, Name: person.FullName, Phone: person.Phone, SyncedAt: database.OrNull(synced)}, nil
}

// History is what happened to a load, oldest first.
func (p *Page) History(ctx context.Context, sh shipments.Shipment) ([]shipments.Event, error) {
	events, err := store.New(p.db).ListShipmentEvents(ctx, store.ListShipmentEventsParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("a load's history: %w", err)
	}
	return events, nil
}

// LastSeen is where a load's truck was last seen on its trip; nil for never.
func (p *Page) LastSeen(ctx context.Context, sh shipments.Shipment) (*shipments.Seen, error) {
	seen, err := p.trail.LastSeen(ctx, sh)
	if err != nil {
		return nil, fmt.Errorf("where a load was last seen: %w", err)
	}
	return seen, nil
}

// DriverNames are the names of a company's drivers, whom a history has by their
// IDs.
func (p *Page) DriverNames(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]string, error) {
	drivers, err := p.fleet.DriverNames(ctx, p.db, tenantID)
	if err != nil {
		return nil, fmt.Errorf("the names of the drivers: %w", err)
	}
	names := make(map[uuid.UUID]string, len(drivers))
	for _, d := range drivers {
		names[d.ID] = d.Name
	}
	return names, nil
}

// Stages are the stages of the load's trip, and when it got to each.
func (w Whole) Stages() []domain.Stage {
	reached := map[string]time.Time{domain.StatusPending: w.CreatedAt}
	for _, e := range w.History {
		if e.ToStatus == nil {
			continue
		}
		if stage := domain.StageOf(*e.ToStatus); reached[stage].IsZero() {
			reached[stage] = e.CreatedAt
		}
	}
	// The driver's app says when these were, whenever it was heard from.
	if w.PickedUpAt != nil {
		reached[domain.StatusInTransit] = *w.PickedUpAt
	}
	if w.ActualDelivery != nil {
		reached[domain.StatusDelivered] = *w.ActualDelivery
	}
	return domain.StagesOf(w.Status, reached)
}
