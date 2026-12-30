// Package http is the data module's operations of the API: the download of all that a company
// holds, and the deletion of a company. Who may call each is internal/web's router's to check,
// and the use cases' again.
package http

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/data/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// exports are the downloads (app.Exports).
type exports interface {
	Export(ctx context.Context, by identity.Actor) (app.Export, error)
	Open(ctx context.Context, key string) (io.ReadCloser, error)
}

// companies are deleted by whoever runs Kiflet (app.Companies).
type companies interface {
	Delete(ctx context.Context, by identity.Actor, id uuid.UUID, typed string) error
}

// Handler answers the operations.
type Handler struct{ Deps }

// Deps are what a Handler needs.
type Deps struct {
	Exports   exports
	Companies companies
	// Product is what the app is called.
	Product string
	// Zone is where the companies are.
	Zone *time.Location
	// KeptDays is how long a finished load keeps its customer's details.
	KeptDays int
	Log      *slog.Logger
}

// New makes a Handler.
func New(d Deps) *Handler { return &Handler{d} }

// DeleteCompany deletes a company for good.
func (h *Handler) DeleteCompany(
	ctx context.Context, r api.DeleteCompanyRequestObject,
) (api.DeleteCompanyResponseObject, error) {
	if err := h.Companies.Delete(ctx, identity.ActorFrom(ctx), r.Id, r.Body.Confirm); err != nil {
		return nil, err
	}
	return api.DeleteCompany200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
