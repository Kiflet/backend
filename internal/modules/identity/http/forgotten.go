package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// ForgotPassword sends someone of the office a way to choose a new password.
// The answer doesn't say whether anyone signs in with what they typed.
func (h *Handler) ForgotPassword(
	ctx context.Context, r api.ForgotPasswordRequestObject,
) (api.ForgotPasswordResponseObject, error) {
	sent, err := h.access.ForgotPassword(ctx, r.Body.Identifier, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.ForgotPassword200JSONResponse{By: api.ForgotPassword200JSONResponseBodyBy(sent.By), To: sent.To}, nil
}

// GetPasswordReset is whose password a link changes.
func (h *Handler) GetPasswordReset(
	ctx context.Context, r api.GetPasswordResetRequestObject,
) (api.GetPasswordResetResponseObject, error) {
	who, err := h.access.ResetFor(ctx, r.Token)
	if err != nil {
		return nil, err
	}
	return api.GetPasswordReset200JSONResponse{Name: who.Name, Email: who.Email}, nil
}

// ResetPassword changes a password with a link, and signs its owner in.
func (h *Handler) ResetPassword(
	ctx context.Context, r api.ResetPasswordRequestObject,
) (api.ResetPasswordResponseObject, error) {
	in, err := h.access.ResetByLink(ctx, r.Token, r.Body.NewPassword, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.ResetPassword201JSONResponse{SignedInJSONResponse: h.signedIn(in, false)}, nil
}

// ResetPasswordByCode changes one with a code from a text.
func (h *Handler) ResetPasswordByCode(
	ctx context.Context, r api.ResetPasswordByCodeRequestObject,
) (api.ResetPasswordByCodeResponseObject, error) {
	in, err := h.access.ResetByCode(ctx, r.Body.Phone, r.Body.Code, r.Body.NewPassword, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.ResetPasswordByCode201JSONResponse{SignedInJSONResponse: h.signedIn(in, false)}, nil
}
