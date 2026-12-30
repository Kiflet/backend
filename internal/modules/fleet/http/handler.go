// Package http is the fleet module's operations of the API: the vehicles and the
// drivers. Each reads its request, calls one
// use case and writes the answer; who may call it is internal/web's router's
// to check, and again the use case's.
package http

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
)

// vehicles are the use cases about vehicles (app.Vehicles).
type vehicles interface {
	List(ctx context.Context, tenantID uuid.UUID, tab domain.Tab, search string) (domain.VehicleList, error)
	Page(ctx context.Context, tenantID, id uuid.UUID) (app.VehiclePage, error)
	Create(ctx context.Context, by identity.Actor, d domain.Details) (fleet.Vehicle, error)
	Update(ctx context.Context, by identity.Actor, c app.VehicleChange) error
}

// drivers are the use cases about drivers (app.Drivers).
type drivers interface {
	List(ctx context.Context, tenantID uuid.UUID, tab domain.Tab, search string) (app.DriversPage, error)
	Options(ctx context.Context, tenantID uuid.UUID) (app.DriverOptions, error)
	Driver(ctx context.Context, tenantID, id uuid.UUID) (identity.Account, error)
	Page(ctx context.Context, tenantID, id uuid.UUID) (app.DriverPage, error)
	Report(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error)
	Add(ctx context.Context, by identity.Actor, in app.DriverDetails) (identity.Added, error)
	Change(ctx context.Context, by identity.Actor, c app.DriverChange) error
	SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error
	ResetPIN(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Added, error)
	RemoveDetails(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// directory is the list of drivers that the public API gives (app.Drivers).
type directory interface {
	Find(ctx context.Context, tenantID uuid.UUID, f app.DriverFilter) ([]domain.ListedDriver, error)
}

// crew is who of the drivers is at work, for the overview (app.Drivers).
type crew interface {
	Crew(ctx context.Context, tenantID uuid.UUID) (app.CrewPage, error)
}

// papers are the use cases about papers (app.Papers).
type papers interface {
	RemindDriver(ctx context.Context, by identity.Actor, driverID uuid.UUID) error
}

// Handler answers the operations.
type Handler struct {
	vehicles  vehicles
	drivers   drivers
	directory directory
	crew      crew
	papers    papers
	site      string
	readOnly  func(*identity.Principal) bool
	today     func() time.Time
}

// Deps are what a Handler needs.
type Deps struct {
	Vehicles  vehicles
	Drivers   drivers
	Directory directory
	Crew      crew
	Papers    papers
	// Site is the address that the driver app is under.
	Site string
	// ReadOnly says whether the caller's company may add nothing to its
	// account, because it hasn't paid.
	ReadOnly func(*identity.Principal) bool
	// Today is the time where the companies are.
	Today func() time.Time
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{
		vehicles: d.Vehicles, drivers: d.Drivers, directory: d.Directory, crew: d.Crew, papers: d.Papers,
		site: d.Site, readOnly: d.ReadOnly, today: d.Today,
	}
}
