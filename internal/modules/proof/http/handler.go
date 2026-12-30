// Package http is the proof module's operations of the API: the office's review of
// the deliveries held for it, the pictures of a delivery, and the uploads of the
// drivers' apps. Each reads its request, calls one use case and writes the answer;
// who may call it is internal/web's router's to check. A driver's app sends the
// deliveries themselves with everything else that it recorded (the driver sync).
package http

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/proof/app"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

// loads find a company's loads (shipments/app.Dispatch).
type loads interface {
	Find(ctx context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error)
}

// proofs are the use cases about the deliveries recorded (app.Proofs).
type proofs interface {
	Accept(ctx context.Context, by identity.Actor, load, id uuid.UUID) (shipments.Shipment, error)
	Dismiss(ctx context.Context, by identity.Actor, load, id uuid.UUID) error
	Picture(ctx context.Context, tenantID, load, id uuid.UUID, n int) (proof.Picture, error)
}

// uploads are the use cases about the files that an app sends first (app.Uploads).
type uploads interface {
	Prepare(ctx context.Context, by identity.Actor, files []domain.File) ([]app.Ticket, error)
	Receive(ctx context.Context, sent app.Sent) error
}

// Handler answers the operations.
type Handler struct {
	loads   loads
	proofs  proofs
	uploads uploads
	site    string
}

// Deps are what a Handler needs.
type Deps struct {
	Loads   loads
	Proofs  proofs
	Uploads uploads
	// Site is the public address, which the tracking page is under.
	Site string
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{loads: d.Loads, proofs: d.Proofs, uploads: d.Uploads, site: d.Site}
}

// find is the load that a path names, and one of its proofs.
func (h *Handler) find(ctx context.Context, tenantID uuid.UUID, ref, pod string) (load, id uuid.UUID, err error) {
	found, err := h.loads.Find(ctx, tenantID, ref)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	if id, err = uuid.Parse(pod); err != nil {
		return uuid.Nil, uuid.Nil, apperror.NotFound("Delivery record not found.")
	}
	return found.ID, id, nil
}

// AcceptHeldDelivery completes a load with a delivery that was held for review.
func (h *Handler) AcceptHeldDelivery(
	ctx context.Context, r api.AcceptHeldDeliveryRequestObject,
) (api.AcceptHeldDeliveryResponseObject, error) {
	by := identity.ActorFrom(ctx)
	load, id, err := h.find(ctx, by.TenantID, r.Ref, r.Pod)
	if err != nil {
		return nil, err
	}
	sh, err := h.proofs.Accept(ctx, by, load, id)
	if err != nil {
		return nil, err
	}
	return delivered{version: sh.Version, load: shipments.AsJSON(sh, h.site, apihttp.Language(ctx))}, nil
}

// delivered is a load as it is once a delivery completed it, as the operations that
// change one answer with it, and its version as the ETag. It is shipments.JSON, as
// webhooks send it, and not the generated type, which leaves out what is null.
type delivered struct {
	version int32
	load    shipments.JSON
}

// VisitAcceptHeldDeliveryResponse writes the answer.
func (d delivered) VisitAcceptHeldDeliveryResponse(w http.ResponseWriter) error {
	w.Header().Set("ETag", versions.Tag(d.version))
	apihttp.WriteJSON(w, http.StatusOK, d.load)
	return nil
}

// DismissHeldDelivery leaves the load as it is.
func (h *Handler) DismissHeldDelivery(
	ctx context.Context, r api.DismissHeldDeliveryRequestObject,
) (api.DismissHeldDeliveryResponseObject, error) {
	by := identity.ActorFrom(ctx)
	load, id, err := h.find(ctx, by.TenantID, r.Ref, r.Pod)
	if err != nil {
		return nil, err
	}
	if err := h.proofs.Dismiss(ctx, by, load, id); err != nil {
		return nil, err
	}
	return api.DismissHeldDelivery200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}

// GetDeliveryPicture is the signature or a photo of one of a load's proofs.
func (h *Handler) GetDeliveryPicture(
	ctx context.Context, r api.GetDeliveryPictureRequestObject,
) (api.GetDeliveryPictureResponseObject, error) {
	tenantID := identity.ActorFrom(ctx).TenantID
	load, id, err := h.find(ctx, tenantID, r.Ref, r.Pod)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(r.N)
	if err != nil {
		return nil, apperror.NotFound("File not found.")
	}
	found, err := h.proofs.Picture(ctx, tenantID, load, id, n)
	if err != nil {
		return nil, err
	}
	return picture(found), nil
}

type picture proof.Picture

// VisitGetDeliveryPictureResponse writes the picture.
func (p picture) VisitGetDeliveryPictureResponse(w http.ResponseWriter) error {
	return apihttp.WritePicture(w, p.ContentType, p.Content)
}
