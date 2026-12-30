// Package http is the tracking module's operations of the API: where a load's truck has
// been, for its page and as a file, and the map of a company's trucks and loads. Each
// reads its request, calls one use case and writes the answer; who may call it is
// internal/web's router's to check. A driver's app sends its positions with everything
// else that it recorded (the driver sync).
package http

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
)

// loads find a company's loads (shipments/app.Dispatch).
type loads interface {
	Find(ctx context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error)
}

// trips are the roads that loads were driven (app.Trips).
type trips interface {
	Trail(ctx context.Context, load shipments.Shipment) (trail []domain.Position, capped bool, err error)
	Every(ctx context.Context, load shipments.Shipment) ([]domain.Position, error)
}

// fleetMap is where a company's drivers and loads are (app.Map).
type fleetMap interface {
	Fleet(ctx context.Context, tenantID uuid.UUID) (domain.Fleet, error)
}

// Handler answers the operations.
type Handler struct {
	loads loads
	trips trips
	fleet fleetMap
	now   func() time.Time
	zone  *time.Location
}

// Deps are what a Handler needs.
type Deps struct {
	Loads loads
	Trips trips
	Map   fleetMap
	Now   func() time.Time
	// Zone is where the companies are, whose time the file is in.
	Zone *time.Location
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{loads: d.Loads, trips: d.Trips, fleet: d.Map, now: d.Now, zone: d.Zone}
}
