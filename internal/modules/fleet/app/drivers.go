package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// database.Pool, as the use cases about drivers use it.
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// accounts opens and changes what a driver signs in with
// (identity/app.Accounts).
type accounts interface {
	Open(ctx context.Context, tx *database.Tx, n identity.NewAccount) (identity.Added, error)
	Hold(ctx context.Context, tx *database.Tx, company, id uuid.UUID) (identity.Account, error)
	Save(ctx context.Context, tx *database.Tx, was identity.Account, now identity.Contact) (identity.Account, error)
	SetActive(ctx context.Context, tx *database.Tx, company, id uuid.UUID, active bool) error
}

// access gives a driver a PIN to sign in with once (identity/app.Access).
type access interface {
	GiveTemporary(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Temporary, error)
}

// details removes what identifies someone who left, everywhere it is kept.
type details interface {
	AnonymisePerson(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// places are the drivers that a company's plan has places for (billing's).
type places interface {
	DriverPlaces(ctx context.Context, conn database.Conn, tenantID uuid.UUID) (fleet.Places, error)
	// RequirePlace refuses another active driver to a company that hasn't paid,
	// or whose plan has no place left. It holds the company until tx ends, so
	// that two drivers added at once can't both take the last one.
	RequirePlace(ctx context.Context, tx *database.Tx, tenantID uuid.UUID) error
}

// work is what drivers have carried (shipments').
type work interface {
	DriverLoads(ctx context.Context, tenantID, driverID uuid.UUID, limit int32) ([]fleet.Load, error)
	// DriverRecord is their record, with Lately since a time.
	DriverRecord(ctx context.Context, tenantID, driverID uuid.UUID, since time.Time) (fleet.DriverRecord, error)
	// CountDriverLoads is how many loads they have now.
	CountDriverLoads(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) (int64, error)
}

// trail is where drivers have been (tracking/app.Map).
type trail interface {
	// LastPosition is nil for a driver who was never seen.
	LastPosition(ctx context.Context, tenantID, driverID uuid.UUID) (*fleet.Position, error)
}

// phones are the phones that drivers use, and what they report of themselves
// (driversync/app.Phones).
type phones interface {
	List(ctx context.Context, tenantID, driverID uuid.UUID) ([]driversync.Device, error)
	ListDiagnostics(ctx context.Context, tenantID, driverID uuid.UUID) ([]driversync.Diagnostics, error)
	Diagnostics(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error)
}

// Drivers is what the office does with its drivers (FR-004, FR-031). What they
// sign in with is identity's: here it is opened, changed and closed together
// with what is the fleet's own.
type Drivers struct {
	db        db
	fleet     Fleet
	accounts  accounts
	access    access
	details   details
	people    people
	companies companies
	places    places
	work      work
	trail     trail
	phones    phones
	alerts    alerts
	texts     texts
	audit     auditLog
	site      string
	today     func() time.Time
}

// DriversDeps are what Drivers needs of the rest of the app.
type DriversDeps struct {
	DB        db
	Accounts  accounts
	Access    access
	Details   details
	People    people
	Companies companies
	Places    places
	Work      work
	Trail     trail
	Phones    phones
	Alerts    alerts
	Texts     texts
	Audit     auditLog
	// Site is the address that the driver app is under.
	Site string
	// Today is the time where the companies are.
	Today func() time.Time
}

// NewDrivers makes it.
func NewDrivers(d DriversDeps) *Drivers {
	return &Drivers{
		db: d.DB, accounts: d.Accounts, access: d.Access, details: d.Details, people: d.People, companies: d.Companies,
		places: d.Places, work: d.Work, trail: d.Trail, phones: d.Phones, alerts: d.Alerts, texts: d.Texts,
		audit: d.Audit, site: d.Site, today: d.Today,
	}
}

// Driver is what one of a company's drivers signs in with. Somebody of the
// office isn't a driver.
func (d *Drivers) Driver(ctx context.Context, tenantID, id uuid.UUID) (identity.Account, error) {
	who, err := d.people.Account(ctx, d.db, tenantID, id)
	if err != nil {
		return identity.Account{}, err
	}
	if !who.IsDriver() {
		return identity.Account{}, fleet.ErrNoDriver
	}
	return who, nil
}

// hold is a driver about to be changed, held until the transaction ends.
func (d *Drivers) hold(ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID) (identity.Account, error) {
	who, err := d.accounts.Hold(ctx, tx, tenantID, id)
	if errors.Is(err, identity.ErrNoUser) || err == nil && !who.IsDriver() {
		return identity.Account{}, fleet.ErrNoDriver
	}
	return who, err
}

// expected is Expected.Check, for a driver whose details can still be changed.
func expected(v versions.Expected, who identity.Account) error {
	if who.DetailsRemovedAt != nil {
		return identity.ErrAnonymised
	}
	return v.Check(who.Version)
}

// setProfile records what of a driver is the fleet's own. A driver can be
// without either.
func setProfile(
	ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID, vehicle *uuid.UUID, licence *time.Time,
) error {
	err := store.New(tx).SetDriverProfile(ctx, store.SetDriverProfileParams{
		ID: id, TenantID: tenantID, VehicleID: vehicle, LicenceExpiresOn: licence,
	})
	if err != nil {
		return fmt.Errorf("record a driver's vehicle and licence: %w", err)
	}
	return nil
}
