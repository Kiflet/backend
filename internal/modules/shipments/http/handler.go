// Package http is the shipments module's operations of the API: booking a load,
// changing it, giving it to a driver, moving it on and writing about it, for the
// dashboard and for a company's own systems. Each reads its request, calls one use case and writes the answer;
// who may call it is internal/web's router's to check. The rest of a load's
// operations are still internal/web's.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/versions"
)

// bookings are the use cases about what is booked (app.Dispatch).
type bookings interface {
	Load(ctx context.Context, tenantID, id uuid.UUID) (shipments.Shipment, error)
	Find(ctx context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error)
	Book(ctx context.Context, by identity.Actor, b domain.Booking, crew app.Crew) (shipments.Shipment, error)
	Edit(ctx context.Context, by identity.Actor, e app.Edit) (shipments.Shipment, error)
	Estimate(ctx context.Context, tenantID uuid.UUID, from, to, leaves string) (domain.Estimate, error)
	Options(ctx context.Context, tenantID, id uuid.UUID) (app.Options, error)
}

// imports are the use cases about booking from a file (app.Dispatch).
type imports interface {
	Company(ctx context.Context, tenantID uuid.UUID) (tenancy.Company, error)
	CheckImport(file []byte) (domain.Import, error)
	BookImport(ctx context.Context, by identity.Actor, file []byte) ([]shipments.Shipment, error)
}

// assignments are the use cases about who carries a load (app.Dispatch).
type assignments interface {
	Assign(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, crew app.Crew,
	) (shipments.Shipment, error)
	Unassign(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected,
	) (shipments.Shipment, error)
	AssignMany(ctx context.Context, by identity.Actor, ids []uuid.UUID, crew app.Crew) ([]app.Assigned, error)
	Reopen(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected,
	) (shipments.Shipment, error)
}

// moves are the use cases about how a load gets on (app.Moves).
type moves interface {
	Change(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
	) (shipments.Shipment, error)
	Cancel(
		ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, reason, note string,
	) (shipments.Shipment, error)
}

// notes are the use cases about what is written of a load (app.Notes).
type notes interface {
	Add(ctx context.Context, by identity.Actor, id uuid.UUID, note string) error
	WriteToDriver(ctx context.Context, by identity.Actor, id uuid.UUID, message string, bySMS bool) (bool, error)
}

// Handler answers the operations.
type Handler struct {
	bookings    bookings
	imports     imports
	assignments assignments
	moves       moves
	notes       notes
	site        string
}

// Deps are what a Handler needs.
type Deps struct {
	Bookings    bookings
	Imports     imports
	Assignments assignments
	Moves       moves
	Notes       notes
	// Site is the public address, which the tracking page is under.
	Site string
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{
		bookings: d.Bookings, imports: d.Imports, assignments: d.Assignments, moves: d.Moves, notes: d.Notes,
		site: d.Site,
	}
}
