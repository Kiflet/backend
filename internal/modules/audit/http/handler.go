// Package http is the audit module's operations of the API: a company's own
// log, and every company's for the platform's operator. Each reads its request,
// calls one use case and writes the answer.
package http

import (
	"context"
	"time"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/identity"
)

// reader reads the log (app.Reader).
type reader interface {
	Company(ctx context.Context, by identity.Actor, after audit.Place) (app.CompanyPage, error)
	Search(ctx context.Context, by identity.Actor, f audit.Filter) (app.OperatorPage, error)
}

// Handler answers the operations.
type Handler struct {
	log  reader
	zone *time.Location
}

// Deps are what a Handler needs.
type Deps struct {
	Log reader
	// Zone is where the companies are: a day is a day there.
	Zone *time.Location
}

// New makes a Handler.
func New(d Deps) *Handler { return &Handler{log: d.Log, zone: d.Zone} }
