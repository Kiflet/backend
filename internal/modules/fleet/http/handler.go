// Package http is the fleet module's operations of the API: the vehicles, and
// the reminder of a licence that runs out. Each reads its request, calls one
// use case and writes the answer; who may call it is internal/web's router's
// to check, and again the use case's.
package http

import (
	"context"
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

// papers are the use cases about papers (app.Papers).
type papers interface {
	RemindDriver(ctx context.Context, by identity.Actor, driverID uuid.UUID) error
}

// Handler answers the operations.
type Handler struct {
	vehicles vehicles
	papers   papers
	readOnly func(*identity.Principal) bool
	today    func() time.Time
}

// Deps are what a Handler needs.
type Deps struct {
	Vehicles vehicles
	Papers   papers
	// ReadOnly says whether the caller's company may add nothing to its
	// account, because it hasn't paid.
	ReadOnly func(*identity.Principal) bool
	// Today is the time where the companies are.
	Today func() time.Time
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{vehicles: d.Vehicles, papers: d.Papers, readOnly: d.ReadOnly, today: d.Today}
}
