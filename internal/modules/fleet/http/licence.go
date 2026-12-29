package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// RemindLicence texts a driver to renew their licence.
func (h *Handler) RemindLicence(
	ctx context.Context, r api.RemindLicenceRequestObject,
) (api.RemindLicenceResponseObject, error) {
	if err := h.papers.RemindDriver(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.RemindLicence200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
