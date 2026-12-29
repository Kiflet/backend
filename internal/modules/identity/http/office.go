package http

import (
	"context"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// SignIn signs someone of the office in to the dashboard.
func (h *Handler) SignIn(ctx context.Context, r api.SignInRequestObject) (api.SignInResponseObject, error) {
	remember := database.OrZero(r.Body.Remember)
	in, err := h.access.SignInStaff(ctx, app.StaffDetails{
		Identifier: r.Body.Identifier, Password: r.Body.Password, Remember: remember,
	}, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.SignIn201JSONResponse{SignedInJSONResponse: h.signedIn(in, remember)}, nil
}

// signedIn is the answer for someone who has just signed in: the session's
// cookie, and what the web app needs to choose the next page. The cookie goes
// when the browser closes, unless they asked to be remembered.
func (h *Handler) signedIn(in *identity.SignedIn, remember bool) api.SignedInJSONResponse {
	var until time.Time
	if remember {
		until = in.ExpiresAt
	}
	set := h.cookies.For(in.Token, until).String()
	return api.SignedInJSONResponse{
		Body:    Welcome(in.Principal),
		Headers: api.SignedInResponseHeaders{SetCookie: &set},
	}
}

// Welcome is what the web app is told of someone who has just signed in.
func Welcome(p *identity.Principal) api.SignedIn {
	return api.SignedIn{
		MustChangePassword: p.MustChangeCredential,
		Role: api.CodeLabel{
			Code: p.Role, Label: text.Label(text.English, text.Office, text.KindRole, p.Role),
		},
	}
}

// SignOut ends the session the request came with. There may be none: one that
// has already ended is no error, and its cookie goes all the same.
func (h *Handler) SignOut(ctx context.Context, _ api.SignOutRequestObject) (api.SignOutResponseObject, error) {
	if p := identity.PrincipalFrom(ctx); p != nil {
		if err := h.access.SignOut(ctx, identity.ActorFrom(ctx), p.SessionID); err != nil {
			return nil, err
		}
	}
	return signedOut{h.cookies.Ended()}, nil
}

// ChangePassword gives the caller the password they chose.
func (h *Handler) ChangePassword(
	ctx context.Context, r api.ChangePasswordRequestObject,
) (api.ChangePasswordResponseObject, error) {
	err := h.access.ChangePassword(ctx, identity.ActorFrom(ctx), identity.PrincipalFrom(ctx).SessionID,
		database.OrZero(r.Body.CurrentPassword), r.Body.NewPassword)
	if err != nil {
		return nil, err
	}
	return api.ChangePassword200JSONResponse{OKJSONResponse: done}, nil
}

// ResendEmailVerification emails the caller another link to confirm their
// address.
func (h *Handler) ResendEmailVerification(
	ctx context.Context, _ api.ResendEmailVerificationRequestObject,
) (api.ResendEmailVerificationResponseObject, error) {
	if err := h.access.ResendConfirmation(ctx, identity.ActorFrom(ctx)); err != nil {
		return nil, err
	}
	return api.ResendEmailVerification200JSONResponse{OKJSONResponse: done}, nil
}

// VerifyEmail confirms an address with the link sent to it.
func (h *Handler) VerifyEmail(
	ctx context.Context, r api.VerifyEmailRequestObject,
) (api.VerifyEmailResponseObject, error) {
	email, err := h.access.ConfirmEmail(ctx, r.Token, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.VerifyEmail200JSONResponse{Email: email}, nil
}
