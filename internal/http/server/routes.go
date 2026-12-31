package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/identity"
)

// middleware is what goes before a handler.
type middleware = func(http.Handler) http.Handler

// OpsHandler is what a process without the web role serves: its health
// for Docker, and its figures for Prometheus.
func (s *Server) OpsHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer)
	s.mountHealth(r)
	return r
}

// Handler is the complete HTTP interface.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.client, everyCompany, requestID, s.recoverer, s.logRequests, s.securityHeaders, crossOrigin)
	s.mountHealth(r)

	r.Handle("/static/*", http.StripPrefix("/static/", s.staticFiles()))
	r.Get("/favicon.ico", favicon)
	r.Get("/robots.txt", robots)
	// The driver app. Its service worker is served from /driver/ so that its
	// scope covers the app.
	r.Get("/driver", http.RedirectHandler("/driver/", http.StatusMovedPermanently).ServeHTTP)
	r.Get("/driver/*", s.driverApp)

	limits := s.limits()
	r.Route("/api/v1", func(r chi.Router) {
		s.mountDriver(r, limits)
		r.Group(func(r chi.Router) {
			r.Use(limits.general, decompressBody)
			s.mountDriverSignIn(r, limits)
			s.mountCustomers(r, limits)
			s.mountSignIn(r, limits)
			s.mountOffice(r, limits)
			s.mountOperator(r)
			s.mountPublicAPI(r, limits)
		})
	})
	// The providers' calls, each checked by the provider's secret or
	// signature; not the API, so not in its specification
	// (docs/architecture.md, section 11).
	r.Route("/api/callbacks", func(r chi.Router) {
		r.Use(limits.general, decompressBody)
		s.mountCallbacks(r)
	})
	if s.Simulator != nil {
		r.Group(func(r chi.Router) {
			r.Use(limits.general, limits.lookup)
			s.mountSimulator(r)
		})
	}
	// Kiflet/web's live updates.
	r.With(limits.general).With(s.staff()...).Get("/ws", s.live)

	r.NotFound(notFound)
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	})
	return r
}

// notFound answers for an address nothing here has.
func notFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		refuse(w, r, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	http.NotFound(w, r)
}

// mountDriver adds the driver app's signed-in calls, and the settings it
// fetches as it starts.
func (s *Server) mountDriver(r chi.Router, l limits) {
	ops := s.Operations
	r.Group(func(r chi.Router) {
		r.Use(l.driverAddress)
		r.Get("/driver/config", ops.GetDriverConfig)
		// A file PUT to the API's own upload URL, which is signed; the
		// app sends no token with it, as with a presigned one.
		r.Put("/driver/uploads/{id}", ops.DriverUploadFile)

		r.Group(func(r chi.Router) {
			r.Use(l.perDriver, decompressBody, s.requireDriver)
			r.Post("/driver/logout", ops.DriverSignOut)
			r.Post("/driver/push-token", ops.RegisterPushToken)
			r.Post("/driver/diagnostics", s.Noted(s.Replays.Once(ops.SendDriverDiagnostics)))
			r.Group(func(r chi.Router) {
				r.Use(s.requireAppVersion)
				r.Post("/driver/pin", ops.ChangeDriverPIN)
				r.Post("/driver/sync", s.Noted(ops.DriverSync))
				r.Post("/driver/uploads", ops.DriverPrepareUploads)
			})
		})
	})
}

// mountDriverSignIn adds how a driver signs in, and gets a new PIN.
func (s *Server) mountDriverSignIn(r chi.Router, l limits) {
	r = r.With(s.requireAppVersion)
	r.With(l.signIn).Post("/driver/login", s.Operations.DriverSignIn)
	r.With(l.strict).Post("/driver/pin-reset/request", s.Operations.RequestDriverPINReset)
	r.With(l.strict).Post("/driver/pin-reset/confirm", s.Operations.ConfirmDriverPINReset)
}

// mountOperator adds the pages of Kiflet's operator (FR-049). A question is
// read, answered and closed as the company does it (mountAccount).
func (s *Server) mountOperator(r chi.Router) {
	ops, once := s.Operations, s.Replays.Once
	r.Route("/platform", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, requireOwnPassword, s.requireRole((*identity.Principal).IsPlatformAdmin))
		readable(r).Get("/companies", ops.ListCompanies)
		r.Get("/companies/{id}", ops.GetCompany)
		r.Post("/companies/{id}/trial", once(ops.ExtendTrial))
		r.Put("/companies/{id}/offer", ops.SetEnterpriseOffer)
		r.Delete("/companies/{id}/offer", ops.WithdrawEnterpriseOffer)
		r.Post("/companies/{id}/suspend", ops.SuspendCompany)
		r.Post("/companies/{id}/restore", ops.RestoreCompany)
		r.Post("/companies/{id}/delete", ops.DeleteCompany)
		r.Get("/billing", ops.GetPlatformBilling)
		r.Get("/invoices/{id}", ops.GetPlatformInvoice)
		r.Post("/invoices/{id}/paid", once(ops.MarkInvoicePaid))
		r.Post("/invoices/{id}/cancel", ops.CancelInvoice)
		r.Post("/payments/{id}/refunded", once(ops.MarkPaymentRefunded))
		readable(r).Get("/tickets", ops.ListPlatformTickets)
		r.Get("/audit", ops.ListPlatformAudit)
		r.Get("/health", ops.GetPlatformHealth)
	})
}

// mountCallbacks adds what the SMS and payment providers call.
func (s *Server) mountCallbacks(r chi.Router) {
	r.Post("/sms/inbound", s.Texts.Received)
	r.Post("/sms/status", s.Texts.Reported)
	// Each payment provider's calls: how a payment went, and for one
	// whose payers pay by reference, the look-ups before it.
	for provider, calls := range s.Payments {
		at := "/payments/" + provider
		r.Mount(at, http.StripPrefix("/api/callbacks"+at, calls))
	}
}

// mountSimulator adds what stands in for the providers' side while payments
// are simulated: a checkout page, and CBE Birr's app and servers.
func (s *Server) mountSimulator(r chi.Router) {
	r.Get("/dev/payments/{reference}", s.Simulator.Checkout)
	r.Post("/dev/payments/{reference}", s.Simulator.Answer)
	r.Get("/dev/cbebirr", s.Simulator.CBEBirr)
	r.Post("/dev/cbebirr", s.Simulator.CBEBirr)
}
