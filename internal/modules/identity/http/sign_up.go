package http

import (
	"context"
	"net/http"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// signUpKey is where ReadSignUp puts the token of a sign-up.
type signUpKey struct{}

// ReadSignUp gives the operations of signing up the token in the sign-up's
// cookie, if the request has one.
func ReadSignUp(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(signUpCookie); err == nil {
			r = r.WithContext(context.WithValue(r.Context(), signUpKey{}, c.Value))
		}
		next.ServeHTTP(w, r)
	})
}

func signUpToken(ctx context.Context) string {
	token, _ := ctx.Value(signUpKey{}).(string)
	return token
}

// GetSignupOptions is what the form for signing up offers.
func (h *Handler) GetSignupOptions(
	context.Context, api.GetSignupOptionsRequestObject,
) (api.GetSignupOptionsResponseObject, error) {
	return h.options, nil
}

// StartSignup checks the form, and texts a code to the admin's phone. Only the
// browser that filled the form in can finish: it alone has the cookie.
func (h *Handler) StartSignup(
	ctx context.Context, r api.StartSignupRequestObject,
) (api.StartSignupResponseObject, error) {
	token, waiting, err := h.signUp.Start(ctx, domain.SignUp{
		Company: r.Body.Company, City: valueOf(r.Body.City),
		Admin:    domain.Details{Name: r.Body.FullName, Phone: r.Body.Phone, Email: r.Body.Email},
		Password: r.Body.Password, Plan: valueOf(r.Body.Plan), Cycle: valueOf(r.Body.Cycle),
	})
	if err != nil {
		return nil, err
	}
	set := h.cookies.SignUp(token).String()
	return api.StartSignup201JSONResponse{
		Body: pending(waiting), Headers: api.StartSignup201ResponseHeaders{SetCookie: &set},
	}, nil
}

// GetSignup is the sign-up that waits for its code.
func (h *Handler) GetSignup(ctx context.Context, _ api.GetSignupRequestObject) (api.GetSignupResponseObject, error) {
	waiting, err := h.signUp.Waiting(ctx, signUpToken(ctx))
	if err != nil {
		return nil, err
	}
	return api.GetSignup200JSONResponse(pending(waiting)), nil
}

func pending(w identity.WaitingSignUp) api.PendingSignup {
	return api.PendingSignup{
		Company: w.Company, City: w.City, FullName: w.Admin, Email: w.Email, Phone: w.Phone,
		Plan: w.Plan, Cycle: w.Cycle,
	}
}

// ResendSignupCode texts another code.
func (h *Handler) ResendSignupCode(
	ctx context.Context, _ api.ResendSignupCodeRequestObject,
) (api.ResendSignupCodeResponseObject, error) {
	if err := h.signUp.Resend(ctx, signUpToken(ctx)); err != nil {
		return nil, err
	}
	return api.ResendSignupCode200JSONResponse{OKJSONResponse: done}, nil
}

// VerifySignup makes the company, with the code from the text, and signs its
// admin in.
func (h *Handler) VerifySignup(
	ctx context.Context, r api.VerifySignupRequestObject,
) (api.VerifySignupResponseObject, error) {
	in, err := h.signUp.Complete(ctx, signUpToken(ctx), r.Body.Code, identity.ClientFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := signedUp{body: welcome(in.Principal), cookies: []*http.Cookie{
		h.cookies.SignUpEnded(), h.cookies.For(in.Token, time.Time{}),
	}}
	out.body.InvoiceId = in.Invoice
	return out, nil
}

// signedUp is the answer that takes the sign-up's cookie away and gives the
// session's. The generated one has room for one of them.
type signedUp struct {
	body    api.SignedIn
	cookies []*http.Cookie
}

// VisitVerifySignupResponse writes it.
func (o signedUp) VisitVerifySignupResponse(w http.ResponseWriter) error {
	for _, c := range o.cookies {
		http.SetCookie(w, c)
	}
	apihttp.WriteJSON(w, http.StatusCreated, o.body)
	return nil
}
