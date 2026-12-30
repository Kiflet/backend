package web

import (
	"cmp"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	customerhttp "github.com/kiflet/backend/internal/modules/customer/http"
	"github.com/kiflet/backend/internal/platform/text"
)

// mountCustomerAPI adds the operations of the pages that customers see to /api/v1:
// tracking a load, finding a phone's loads, and confirming a delivery.
func (s *Server) mountCustomerAPI(r chi.Router, lookup, strict func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		r.With(lookup).Get("/track/{number}", s.ops.TrackShipment)
		r.With(strict).Post("/track/phone", s.ops.RequestTrackingCode)
		r.With(strict).Post("/track/phone/verify", s.ops.VerifyTrackingCode)
		r.With(lookup, customerhttp.ReadPass).Get("/track/mine", s.ops.ListMyShipments)
		r.With(lookup).Get("/confirm/{token}", s.ops.GetDeliveryConfirmation)
		r.With(strict).Post("/confirm/{token}", s.ops.AnswerDeliveryConfirmation)
		r.With(lookup).Get("/confirm/{token}/media/{n}", s.ops.GetDeliveryConfirmationMedia)
	})
}

// appOnly keeps an operation tagged app for Kiflet/web (docs/architecture.md,
// section 11, "Who may call what"): a request with an Authorization header,
// an API key or a driver's token, is refused, so that no integration comes
// to rely on what changes with the web app.
func appOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			writeJSONError(w, r, http.StatusForbidden, "forbidden", "This operation is for Kiflet's own pages. The ones for API keys are in the API's documentation.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// customerCall reports whether the request is for one of the operations of
// customers' pages, whose refusals are in their reader's language.
func customerCall(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/v1/track/") || strings.HasPrefix(r.URL.Path, "/api/v1/confirm/")
}

// customerLang is that language: the one chosen with ?lang=, or else the browser's.
func customerLang(r *http.Request) string {
	if chosen := r.URL.Query().Get("lang"); text.Valid(chosen) {
		return chosen
	}
	return cmp.Or(text.Accept(r.Header.Get("Accept-Language")), text.English)
}
