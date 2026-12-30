package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/versions"
)

// answer is a shipment, as each operation that changes one answers with it, and
// its version as the ETag. It is shipments.JSON, as webhooks send it, and not
// the generated type, which leaves out what is null.
type answer struct {
	status int
	// location is where the shipment is, for a new one.
	location string
	version  int32
	body     any
}

func (a answer) write(w http.ResponseWriter) error {
	w.Header().Set("ETag", versions.Tag(a.version))
	if a.location != "" {
		w.Header().Set("Location", a.location)
	}
	apihttp.WriteJSON(w, a.status, a.body)
	return nil
}

// VisitCreateShipmentResponse writes the answer, as the methods below do for
// their operations.
func (a answer) VisitCreateShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitGetShipmentResponse writes the answer.
func (a answer) VisitGetShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitGetShipmentOverviewResponse writes the answer.
func (a answer) VisitGetShipmentOverviewResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitUpdateShipmentResponse writes the answer.
func (a answer) VisitUpdateShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitAssignShipmentResponse writes the answer.
func (a answer) VisitAssignShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitReopenShipmentResponse writes the answer.
func (a answer) VisitReopenShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitChangeShipmentStatusResponse writes the answer.
func (a answer) VisitChangeShipmentStatusResponse(w http.ResponseWriter) error { return a.write(w) }

// VisitCancelShipmentResponse writes the answer.
func (a answer) VisitCancelShipmentResponse(w http.ResponseWriter) error { return a.write(w) }

// shipment answers with a load.
func (h *Handler) shipment(ctx context.Context, status int, sh shipments.Shipment) answer {
	return answer{status: status, version: sh.Version, body: shipments.AsJSON(sh, h.site, apihttp.Language(ctx))}
}

// changed answers a change to a load. One made from a copy that is no longer
// current is answered with the load as it is now, so that the caller can show it
// and try again from it.
func (h *Handler) changed(ctx context.Context, id uuid.UUID, sh shipments.Shipment, err error) (answer, error) {
	if err == nil {
		return h.shipment(ctx, http.StatusOK, sh), nil
	}
	if !errors.Is(err, versions.ErrMismatch) {
		return answer{}, err
	}
	now, err := h.bookings.Load(ctx, identity.ActorFrom(ctx).TenantID, id)
	if err != nil {
		return answer{}, err
	}
	out := h.shipment(ctx, http.StatusPreconditionFailed, now)
	out.body = map[string]any{"error": apihttp.Mismatch(ctx).Error, "current": out.body}
	return out, nil
}
