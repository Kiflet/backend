package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	customerhttp "github.com/kiflet/backend/internal/modules/customer/http"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
)

// mountCustomers adds the operations of the pages that customers see:
// tracking a load, finding a phone's loads, and confirming a delivery.
func (s *Server) mountCustomers(r chi.Router, l limits) {
	ops := s.Operations
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		lookup, strict := r.With(l.lookup), r.With(l.strict)
		lookup.Get("/track/{number}", ops.TrackShipment)
		strict.Post("/track/phone", ops.RequestTrackingCode)
		strict.Post("/track/phone/verify", ops.VerifyTrackingCode)
		lookup.With(customerhttp.ReadPass).Get("/track/mine", ops.ListMyShipments)
		lookup.Get("/confirm/{token}", ops.GetDeliveryConfirmation)
		strict.Post("/confirm/{token}", ops.AnswerDeliveryConfirmation)
		lookup.Get("/confirm/{token}/media/{n}", ops.GetDeliveryConfirmationMedia)
	})
}

// mountSignIn adds the operations of signing in, signing up and choosing a new
// password, and what the dashboard's frame shows (GET /me).
func (s *Server) mountSignIn(r chi.Router, l limits) {
	ops := s.Operations
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		lookup, strict := r.With(l.lookup), r.With(l.strict)
		r.With(l.signIn).Post("/session", ops.SignIn)
		r.With(s.maybeSession).Delete("/session", ops.SignOut)
		r.With(s.requireSession).Get("/me", ops.GetMe)

		r.Get("/plans", ops.ListPlans)
		r.Get("/signup/options", ops.GetSignupOptions)
		strict.Post("/signup", ops.StartSignup)
		r.With(identityhttp.ReadSignUp).Get("/signup", ops.GetSignup)
		r.With(identityhttp.ReadSignUp, l.strict).Post("/signup/verify", ops.VerifySignup)
		r.With(identityhttp.ReadSignUp, l.strict).Post("/signup/resend", ops.ResendSignupCode)

		strict.Post("/password/forgot", ops.ForgotPassword)
		lookup.Get("/password/reset/{token}", ops.GetPasswordReset)
		strict.Post("/password/reset/{token}", ops.ResetPassword)
		strict.Post("/password/reset-phone", ops.ResetPasswordByCode)
		lookup.Post("/email/verify/{token}", ops.VerifyEmail)
	})
}

// publicRoute is a route of the public API.
type publicRoute struct {
	Method, Path string
	Handler      http.HandlerFunc
}

// publicAPI is every route of the public API (FR-046), under /api/v1: a
// company's own systems booking and following its shipments with an API key.
// They are the dashboard's operations, done as the key's Actor, so the rules
// are the same and the history says which integration did what.
// static/openapi.json describes it, and a test holds the two together.
func (s *Server) publicAPI() []publicRoute {
	ops := s.Operations
	return []publicRoute{
		{http.MethodGet, "/shipments", apihttp.ReadablePages(http.HandlerFunc(ops.ListShipments)).ServeHTTP},
		{http.MethodPost, "/shipments", s.Replays.Once(ops.CreateShipment)},
		{http.MethodGet, "/shipments/{ref}", ops.GetShipment},
		{http.MethodPatch, "/shipments/{ref}", ops.UpdateShipment},
		{http.MethodPost, "/shipments/{ref}/assign", ops.AssignShipment},
		{http.MethodPost, "/shipments/{ref}/cancel", ops.CancelShipment},
		{http.MethodGet, "/shipments/{ref}/events", ops.ShipmentEvents},
		{http.MethodGet, "/drivers", apihttp.ReadableFlag("active", http.HandlerFunc(ops.ListDrivers)).ServeHTTP},
	}
}

// mountPublicAPI adds the public API, for a company's own systems and
// Kiflet/web, and its description.
func (s *Server) mountPublicAPI(r chi.Router, l limits) {
	r.Get("/openapi.json", s.Operations.GetPublicSpecification)
	r.Group(func(r chi.Router) {
		r.Use(s.requireCaller(l.perKey))
		for _, route := range s.publicAPI() {
			r.Method(route.Method, route.Path, route.Handler)
		}
	})
}
