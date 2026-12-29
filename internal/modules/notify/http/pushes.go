package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/api"
)

// RegisterPushToken keeps where to notify a driver's phone, for as long as they
// are signed in on it. The app sends it at sign-in, and whenever Expo gives the
// phone another token.
func (h *Handler) RegisterPushToken(
	ctx context.Context, r api.RegisterPushTokenRequestObject,
) (api.RegisterPushTokenResponseObject, error) {
	driver := identity.PrincipalFrom(ctx)
	err := h.phones.Register(ctx, notify.Phone{
		TenantID: driver.TenantID, DriverID: driver.UserID, SessionID: driver.SessionID,
		DeviceID: r.Body.DeviceId, Platform: string(r.Body.Platform), Token: r.Body.Token,
	})
	if err != nil {
		return nil, err
	}
	return api.RegisterPushToken200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}
