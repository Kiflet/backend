// Package http is the reports module's operations of the API. Each reads its request, asks for
// what it needs and writes the answer; who may call it is internal/web's router's to check.
package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/app"
	"github.com/kiflet/backend/internal/platform/api"
)

// reports are how a company's deliveries went (app.Reports).
type reports interface {
	Build(ctx context.Context, tenantID uuid.UUID, asked app.Asked) (app.Page, error)
}

// loads are how a company's loads stand (shipments/http.Handler).
type loads interface {
	// FillOverview shows one of the overview's groups of loads too; board is its code, or empty.
	FillOverview(ctx context.Context, caller *identity.Principal, board string, out *api.Overview) error
}

// crew is who of a company's drivers is at work (fleet/http.Handler).
type crew interface {
	FillOverview(ctx context.Context, caller *identity.Principal, out *api.Overview) error
}

// alerts are what a company's office was told of (alerts/http.Handler).
type alerts interface {
	// Newest are the newest that are open, and how many are.
	Newest(ctx context.Context, tenantID uuid.UUID, most int) ([]api.Alert, int, error)
}

// system is how Kiflet runs (app.System).
type system interface {
	Health(ctx context.Context, by identity.Actor) (app.Health, error)
}

// Handler answers the operations.
type Handler struct{ Deps }

// Deps are what a Handler needs.
type Deps struct {
	Reports reports
	// Loads, Crew and Alerts are the parts of the overview, each written by its own module.
	Loads  loads
	Crew   crew
	Alerts alerts
	// DriverApp is the address that drivers get the app from.
	DriverApp string
	// System and Server are for whoever runs Kiflet.
	System system
	Server Server
}

// New makes a Handler.
func New(d Deps) *Handler { return &Handler{d} }
