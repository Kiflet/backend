package http

import (
	"context"
	"net/http"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/phone"
)

// RequestTrackingCode texts a code to a phone, if it has loads.
func (h *Handler) RequestTrackingCode(
	ctx context.Context, r api.RequestTrackingCodeRequestObject,
) (api.RequestTrackingCodeResponseObject, error) {
	lang := languageOf(ctx, r.Params.Lang)
	number, err := h.lookups.AskCode(ctx, r.Body.Phone, lang)
	if err != nil {
		return nil, apihttp.In(lang, err)
	}
	return api.RequestTrackingCode200JSONResponse{Phone: number}, nil
}

// VerifyTrackingCode sets the cookie that lists a phone's loads, for its code.
func (h *Handler) VerifyTrackingCode(
	ctx context.Context, r api.VerifyTrackingCodeRequestObject,
) (api.VerifyTrackingCodeResponseObject, error) {
	pass, err := h.lookups.Verify(ctx, r.Body.Phone, r.Body.Code)
	if err != nil {
		return nil, apihttp.In(languageOf(ctx, r.Params.Lang), err)
	}
	var out api.VerifyTrackingCode200JSONResponse
	out.Body.Ok, out.Body.ExpiresAt = true, pass.Until.UTC()
	out.Headers.SetCookie = new(h.cookie(pass).String())
	return out, nil
}

// ListMyShipments are the loads of the phone that the visitor holds.
func (h *Handler) ListMyShipments(
	ctx context.Context, r api.ListMyShipmentsRequestObject,
) (api.ListMyShipmentsResponseObject, error) {
	lang := languageOf(ctx, r.Params.Lang)
	number, loads, err := h.lookups.Loads(ctx, passIn(ctx))
	if err != nil {
		return nil, apihttp.In(lang, err)
	}
	out := api.ListMyShipments200JSONResponse{
		Language: lang, Phone: phone.Mask(number), Shipments: make([]api.TrackedShipmentSummary, len(loads)),
	}
	for i, l := range loads {
		out.Shipments[i] = api.TrackedShipmentSummary{
			TrackingNumber: l.TrackingNumber, Carrier: l.CompanyName, Status: status(lang, l.Status),
			Origin: valueOf(l.OriginCity), Destination: valueOf(l.DestinationCity), BookedAt: l.CreatedAt.UTC(),
			ExpectedAt: apihttp.UTC(l.EstimatedDelivery), DeliveredAt: apihttp.UTC(l.ActualDelivery),
		}
	}
	return out, nil
}

// cookieName is the cookie with a visitor's pass, on the tracking pages only, which
// are Kiflet/web's.
const (
	cookieName = "lookup"
	cookiePath = "/track"
)

func (h *Handler) cookie(pass app.Pass) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: without HTTPS only where the site has none, in development
		Name: cookieName, Value: pass.Token, Path: cookiePath, MaxAge: int(pass.Lasts / time.Second),
		HttpOnly: true, Secure: h.secure, SameSite: http.SameSiteLaxMode,
	}
}

type passKey struct{}

// ReadPass gives ListMyShipments the pass in the visitor's cookie, if the request has
// one.
func ReadPass(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(cookieName); err == nil {
			r = r.WithContext(context.WithValue(r.Context(), passKey{}, c.Value))
		}
		next.ServeHTTP(w, r)
	})
}

func passIn(ctx context.Context) string {
	token, _ := ctx.Value(passKey{}).(string)
	return token
}
