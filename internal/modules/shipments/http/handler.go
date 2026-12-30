// Package http is the shipments module's operations of the API: the list of
// loads, a load's own page, booking one, changing it, giving it to a driver, moving
// it on, writing about it and keeping its papers, for the dashboard and for a
// company's own systems. Each reads its request, calls one use case and writes the
// answer; who may call it is internal/web's router's to check. A load's GPS trail is
// tracking's, and the review of its deliveries is proof's.
package http

import (
	"context"
	"io"
	"iter"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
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

// board is the list of loads (app.Board).
type board interface {
	List(ctx context.Context, tenantID uuid.UUID, f app.Filter, page, length int) ([]app.Listed, int, error)
	Every(ctx context.Context, tenantID uuid.UUID, f app.Filter) iter.Seq2[app.Listed, error]
	Counts(ctx context.Context, tenantID uuid.UUID) (map[string]int, error)
	Names(ctx context.Context, tenantID uuid.UUID) (fleet.Names, error)
	Latest(ctx context.Context, tenantID uuid.UUID, most int) ([]app.Latest, error)
	DeliveredToday(ctx context.Context, tenantID uuid.UUID) (int, error)
}

// views are the views of the list that people save (app.Views).
type views interface {
	List(ctx context.Context, by identity.Actor) ([]app.View, error)
	Save(ctx context.Context, by identity.Actor, name, query string) (app.View, error)
	Remove(ctx context.Context, by identity.Actor, id uuid.UUID) error
}

// papers are the documents kept with a load, and its charges (app.Papers).
type papers interface {
	Documents(ctx context.Context, tenantID, load uuid.UUID) ([]app.Document, error)
	AddDocument(ctx context.Context, by identity.Actor, u app.Upload) (app.Document, error)
	OpenDocument(ctx context.Context, tenantID, load, id uuid.UUID) (app.Document, io.ReadCloser, error)
	RemoveDocument(ctx context.Context, by identity.Actor, load, id uuid.UUID) error
	Charges(ctx context.Context, tenantID, load uuid.UUID) (charges []app.Charge, total int64, err error)
	AddCharge(ctx context.Context, by identity.Actor, load uuid.UUID, description string, santim int64) error
	RemoveCharge(ctx context.Context, by identity.Actor, load, id uuid.UUID) error
}

// whole is all of a load that its own page shows (app.Page).
type whole interface {
	Whole(ctx context.Context, sh shipments.Shipment) (app.Whole, error)
	Waybill(ctx context.Context, sh shipments.Shipment) (app.Waybill, error)
	History(ctx context.Context, sh shipments.Shipment) ([]shipments.Event, error)
	LastSeen(ctx context.Context, sh shipments.Shipment) (*shipments.Seen, error)
	DriverNames(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]string, error)
}

// positions are where a company's drivers were last seen, by their IDs
// (tracking's).
type positions interface {
	LastPositions(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]fleet.Position, error)
}

// Handler answers the operations.
type Handler struct {
	board       board
	views       views
	positions   positions
	bookings    bookings
	imports     imports
	assignments assignments
	moves       moves
	notes       notes
	papers      papers
	page        whole
	readOnly    func(*identity.Principal) bool
	site        string
	now         func() time.Time
	zone        *time.Location
}

// Deps are what a Handler needs.
type Deps struct {
	Board       board
	Views       views
	Positions   positions
	Bookings    bookings
	Imports     imports
	Assignments assignments
	Moves       moves
	Notes       notes
	Papers      papers
	Page        whole
	// ReadOnly says whether a person's company hasn't paid, so that it can't take
	// on new work (billing's).
	ReadOnly func(*identity.Principal) bool
	// Site is the public address, which the tracking page is under.
	Site string
	Now  func() time.Time
	// Zone is where the companies are.
	Zone *time.Location
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{
		board: d.Board, views: d.Views, positions: d.Positions,
		bookings: d.Bookings, imports: d.Imports, assignments: d.Assignments, moves: d.Moves, notes: d.Notes,
		papers: d.Papers, page: d.Page,
		readOnly: d.ReadOnly, site: d.Site, now: d.Now, zone: d.Zone,
	}
}
