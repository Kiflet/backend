// Package http is the tenancy module's operations of the API: a company's
// settings. Each reads its request, calls one use case and writes the answer.
package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/app"
)

// companies are the use cases about a company (app.Companies).
type companies interface {
	Settings(ctx context.Context, by identity.Actor) (tenancy.Company, error)
	ChangeSettings(ctx context.Context, by identity.Actor, c app.SettingsChange) (tenancy.Company, error)
}

// Preview is what a text to customers says, for a sample load.
type Preview struct {
	// Text is which text it is, and Language the one it is in.
	Text, Language string
	Body           string
	Characters     int
	// Parts is how many SMS it takes.
	Parts int
}

// Handler answers the operations.
type Handler struct {
	companies companies
	previews  func(tenancy.Company) []Preview
	planName  func(code string) string
	driverApp string
	keptDays  int
}

// Deps are what a Handler needs.
type Deps struct {
	Companies companies
	// Previews are what a company's texts to its customers say.
	Previews func(tenancy.Company) []Preview
	// PlanName is what a plan is called.
	PlanName func(code string) string
	// DriverApp is the address of the drivers' app.
	DriverApp string
	// KeptDays is how long customers' details are kept after a load is done.
	KeptDays int
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{
		companies: d.Companies, previews: d.Previews, planName: d.PlanName,
		driverApp: d.DriverApp, keptDays: d.KeptDays,
	}
}
