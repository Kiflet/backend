package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// DriverSignIn signs a driver in to the app.
func (h *Handler) DriverSignIn(
	ctx context.Context, r api.DriverSignInRequestObject,
) (api.DriverSignInResponseObject, error) {
	in, err := h.access.SignInDriver(ctx, r.Body.Phone, r.Body.Pin, phoneFrom(ctx, r.Body.DeviceId))
	if err != nil {
		return nil, err
	}
	return api.DriverSignIn200JSONResponse{DriverSignedInJSONResponse: driverSignedIn(in)}, nil
}

// phoneFrom is where a driver's request came from: the app names its phone.
func phoneFrom(ctx context.Context, device *string) identity.ClientInfo {
	from := identity.ClientFrom(ctx)
	from.DeviceID = database.OrZero(device)
	return from
}

func driverSignedIn(in *identity.SignedIn) api.DriverSignedInJSONResponse {
	out := api.DriverSignedInJSONResponse{
		Token: in.Token, ExpiresAt: in.ExpiresAt, MustChangePin: in.Principal.MustChangeCredential,
	}
	out.Driver.Id, out.Driver.Name = in.Principal.UserID, in.Principal.Name
	out.Driver.Phone, out.Driver.Company = in.Principal.Phone, in.Principal.TenantName
	return out
}

// DriverSignOut ends the driver's session.
func (h *Handler) DriverSignOut(
	ctx context.Context, _ api.DriverSignOutRequestObject,
) (api.DriverSignOutResponseObject, error) {
	if err := h.access.SignOut(ctx, identity.ActorFrom(ctx), identity.PrincipalFrom(ctx).SessionID); err != nil {
		return nil, err
	}
	return api.DriverSignOut200JSONResponse{OKJSONResponse: done}, nil
}

// ChangeDriverPIN gives the driver the PIN they chose.
func (h *Handler) ChangeDriverPIN(
	ctx context.Context, r api.ChangeDriverPINRequestObject,
) (api.ChangeDriverPINResponseObject, error) {
	if err := h.access.ChangePIN(ctx, identity.ActorFrom(ctx), r.Body.CurrentPin, r.Body.NewPin); err != nil {
		return nil, err
	}
	return api.ChangeDriverPIN200JSONResponse{OKJSONResponse: done}, nil
}

// RequestDriverPINReset texts a driver a code to choose a new PIN with. The
// answer doesn't say whether the number is a driver's.
func (h *Handler) RequestDriverPINReset(
	ctx context.Context, r api.RequestDriverPINResetRequestObject,
) (api.RequestDriverPINResetResponseObject, error) {
	if err := h.access.ForgotPIN(ctx, r.Body.Phone); err != nil {
		return nil, err
	}
	return api.RequestDriverPINReset200JSONResponse{
		Ok: true, Message: "If this number belongs to a driver, a code is on its way by SMS.",
	}, nil
}

// ConfirmDriverPINReset gives a driver a new PIN with the code, and signs them
// in.
func (h *Handler) ConfirmDriverPINReset(
	ctx context.Context, r api.ConfirmDriverPINResetRequestObject,
) (api.ConfirmDriverPINResetResponseObject, error) {
	in, err := h.access.ResetPIN(ctx, r.Body.Phone, r.Body.Code, r.Body.Pin, phoneFrom(ctx, r.Body.DeviceId))
	if err != nil {
		return nil, err
	}
	return api.ConfirmDriverPINReset200JSONResponse{DriverSignedInJSONResponse: driverSignedIn(in)}, nil
}
