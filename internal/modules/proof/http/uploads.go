package http

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/app"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// DriverPrepareUploads gives a driver's app a storage key and a URL for each file of
// a delivery that it is about to send.
func (h *Handler) DriverPrepareUploads(
	ctx context.Context, r api.DriverPrepareUploadsRequestObject,
) (api.DriverPrepareUploadsResponseObject, error) {
	files := make([]domain.File, len(r.Body.Files))
	for i, f := range r.Body.Files {
		files[i] = domain.File{Kind: f.Kind, Size: f.Size, MD5: f.Md5}
	}
	prepared, err := h.uploads.Prepare(ctx, identity.ActorFrom(ctx), files)
	if err != nil {
		return nil, err
	}
	out := tickets{Uploads: make([]api.UploadTicket, len(prepared))}
	for i, t := range prepared {
		out.Uploads[i] = api.UploadTicket{
			Id: t.ID, Key: t.Key, Kind: t.Kind, Method: http.MethodPut, Url: t.URL, Headers: t.Headers,
			ExpiresAt: t.ExpiresAt.UTC(), Stored: t.Stored,
		}
	}
	return out, nil
}

// tickets are where to put each file. No one between may keep them: whoever has a
// URL may upload to it.
type tickets api.UploadTickets

// VisitDriverPrepareUploadsResponse writes the answer.
func (t tickets) VisitDriverPrepareUploadsResponse(w http.ResponseWriter) error {
	apihttp.WriteJSON(w, http.StatusOK, t)
	return nil
}

// DriverUploadFile stores a file PUT to the API's own URL, when storage can't take
// it directly.
func (h *Handler) DriverUploadFile(
	ctx context.Context, r api.DriverUploadFileRequestObject,
) (api.DriverUploadFileResponseObject, error) {
	id, err := uuid.Parse(r.Id)
	if err != nil {
		return nil, apperror.NotFound("No such upload.")
	}
	err = h.uploads.Receive(ctx, app.Sent{
		ID: id, Token: database.OrZero(r.Params.Token), ContentType: r.ContentType, Body: r.Body,
	})
	if err != nil {
		return nil, err
	}
	return received{}, nil
}

// received is the answer to a file that is in storage.
type received struct{}

// VisitDriverUploadFileResponse writes it. It has nothing in it to keep, and says
// nothing of being kept, as storage's own answer doesn't.
func (received) VisitDriverUploadFileResponse(w http.ResponseWriter) error {
	w.Header().Del("Cache-Control")
	w.WriteHeader(http.StatusNoContent)
	return nil
}
