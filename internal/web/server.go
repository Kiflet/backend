// Package web is the HTTP interface: the dispatcher dashboard, the public
// tracking and confirmation pages, the driver app and its JSON API.
package web

import (
	"context"
	"embed"
	"io/fs"
	"math"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	gorillaws "github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/payments"
	"github.com/kiflet/backend/pkg/websocket"
)

//go:embed templates static
var embedded embed.FS

// Server holds what the handlers need.
type Server struct {
	// driverConfig is the driver app's configuration and its ETag, the
	// same for as long as the process runs.
	driverConfig func() ([]byte, string)

	cfg     *config.Config
	svc     *service.Services
	log     zerolog.Logger
	hub     *websocket.Hub
	pool    *database.Pool
	views   *renderer
	assets  fs.FS
	version string
	// driverBuild is the driver app's version, served as
	// /driver/build.json (driver.go). Nil with DEV_RELOAD, which works it
	// out on each request.
	driverBuild []byte
	upgrader    gorillaws.Upgrader
	mockSMS     bool
	mockMail    bool
	// mockPay is set when payments only pretend to take money, which opens
	// the page standing in for the payer's phone.
	mockPay bool
	started time.Time
	// redis, when set, keeps the request limits' counts, shared by every
	// instance.
	redis redis.UniversalClient
}

// New builds the server.
// rdb, when not nil, shares the request limits between instances.
func New(cfg *config.Config, svc *service.Services, pool *database.Pool, hub *websocket.Hub, rdb redis.UniversalClient, log zerolog.Logger) (*Server, error) {
	var root fs.FS = embedded
	if cfg.DevReload {
		root = os.DirFS("internal/web")
	}
	tpl, err := fs.Sub(root, "templates")
	if err != nil {
		return nil, err
	}
	assets, err := fs.Sub(root, "static")
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, svc: svc, log: log, hub: hub, pool: pool, assets: assets, started: time.Now(), redis: rdb,
		mockSMS: svc.SMS.ProviderName() == "mock", mockMail: svc.Mail.ProviderName() == "mock",
	}
	s.driverConfig = sync.OnceValues(s.buildDriverConfig)
	for _, p := range svc.Billing.Providers() {
		s.mockPay = s.mockPay || p.Mock()
	}
	if cfg.StorageType == "local" {
		dir := cfg.StoragePath
		metrics.WatchDisk(func() float64 {
			free, total, err := diskSpace(dir)
			if err != nil || total == 0 {
				return math.NaN()
			}
			return float64(free) / float64(total)
		})
	}
	s.version = assetVersion(assets)
	if !cfg.DevReload {
		if s.driverBuild, err = driverBuild(assets); err != nil {
			return nil, err
		}
	}
	s.views, err = newRenderer(tpl, s.funcs(), cfg.DevReload)
	if err != nil {
		return nil, err
	}
	s.upgrader = gorillaws.Upgrader{
		ReadBufferSize:   1024,
		WriteBufferSize:  4096,
		HandshakeTimeout: 10 * time.Second,
		CheckOrigin:      s.sameOrigin,
	}
	return s, nil
}

// OpsHandler is what a process without the web role serves: its health
// for Docker, and its figures for Prometheus.
func (s *Server) OpsHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer)
	r.Get("/healthz", s.healthz)
	r.Get("/readyz", s.readyz)
	if s.cfg.MetricsToken != "" {
		r.With(s.requireMetricsToken).Handle("/metrics", promhttp.Handler())
	}
	return r
}

// Handler is the complete HTTP interface.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.clientIP)
	r.Use(s.everyCompany)
	r.Use(requestID)
	r.Use(s.recoverer)
	r.Use(s.logRequests)
	r.Use(s.securityHeaders)

	r.Use(crossOrigin)

	r.Get("/healthz", s.healthz)
	r.Get("/readyz", s.readyz)
	if s.cfg.MetricsToken != "" {
		r.With(s.requireMetricsToken).Handle("/metrics", promhttp.Handler())
	}

	r.Handle("/static/*", http.StripPrefix("/static/", s.staticFiles()))
	r.Get("/favicon.ico", s.favicon)
	r.Get("/robots.txt", s.robots)

	// Requests a minute from one address. Signing in has an allowance of
	// its own: an account locks after five wrong passwords anyway, and a
	// depot's drivers often reach the internet through one carrier address.
	// strict is for what sends a code or checks one.
	signIn := s.limit("sign_in", 30, ipKey)
	strict := s.limit("strict", 10, ipKey)
	lookup := s.limit("lookup", 60, ipKey)
	general := s.limit("general", 600, ipKey)
	// The driver app's API is limited per driver instead, by token, since
	// a depot's phones, or a whole town's, may share one carrier address.
	// The address's own allowance only bounds tokens that aren't good.
	perDriver := s.limit("driver", driverRequestsPerMinute, tokenKey)
	driverAddress := func(next http.Handler) http.Handler { return next }
	if n := s.cfg.DriverAPIPerAddress; n > 0 {
		driverAddress = s.limit("driver_address", n, ipKey)
	}

	// Public pages.
	r.Group(func(r chi.Router) {
		r.Use(general)
		r.Use(s.optionalStaff)
		r.Get("/", s.landing)
		r.Get("/login", s.loginPage)
		r.With(signIn).Post("/login", s.login)
		r.Post("/logout", s.logout)
		r.Get("/signup", s.signupPage)
		r.With(strict).Post("/signup", s.signup)
		r.Get("/signup/verify", s.signupVerifyPage)
		r.With(strict).Post("/signup/verify", s.signupVerify)
		r.With(strict).Post("/signup/resend", s.signupResend)
		r.Get("/forgot", s.forgotPage)
		r.With(strict).Post("/forgot", s.forgot)
		r.Get("/reset/phone", s.resetPhonePage)
		r.With(strict).Post("/reset/phone", s.resetPhone)
		r.With(lookup).Get("/reset/{token}", s.resetPage)
		r.With(strict).Post("/reset/{token}", s.reset)
		r.With(lookup).Get("/verify-email/{token}", s.verifyEmail)

		r.With(lookup).Get("/track", s.trackForm)
		r.With(lookup).Post("/track", s.trackSubmit)
		r.With(lookup).Get("/track/{number}", s.trackPage)
		r.Get("/track/phone", s.trackPhonePage)
		r.With(strict).Post("/track/phone", s.trackPhoneRequest)
		r.With(strict).Post("/track/phone/verify", s.trackPhoneVerify)
		r.Get("/track/mine", s.trackMine)

		r.With(lookup).Get("/c/{token}", s.confirmPage)
		r.With(strict).Post("/c/{token}", s.confirmSubmit)
		r.With(lookup).Get("/c/{token}/media/{n}", s.confirmMedia)

		// Stand in for the providers' side while payments are simulated:
		// a checkout page, and CBE Birr's app and servers.
		if s.mockPay {
			r.With(lookup).Get("/dev/payments/{reference}", s.devPaymentPage)
			r.With(lookup).Post("/dev/payments/{reference}", s.devPaymentAnswer)
			r.With(lookup).Get("/dev/cbebirr", s.devCBEBirr)
			r.With(lookup).Post("/dev/cbebirr", s.devCBEBirr)
		}
	})

	// The driver app shell. The service worker is served from /driver/ so
	// that its scope covers the app.
	r.Get("/driver", http.RedirectHandler("/driver/", http.StatusMovedPermanently).ServeHTTP)
	r.Get("/driver/*", s.driverApp)

	// The API (api/openapi/v1.yaml): the driver app's operations and the
	// public API.
	r.Route("/api/v1", func(r chi.Router) {
		// The driver app's signed-in calls, and the settings it fetches as
		// it starts.
		r.Group(func(r chi.Router) {
			r.Use(driverAddress)
			r.Get("/driver/config", s.apiDriverConfig)
			// A file PUT to the API's own upload URL, which is signed; the
			// app sends no token with it, as with a presigned one.
			r.Put("/driver/uploads/{id}", s.apiReceiveUpload)
			r.Group(func(r chi.Router) {
				r.Use(perDriver, s.decompressBody, s.requireDriver)
				r.Post("/driver/logout", s.apiDriverLogout)
				r.With(s.requireAppVersion).Post("/driver/pin", s.apiChangePIN)
				r.With(s.requireAppVersion).Post("/driver/sync", s.apiSync)
				r.With(s.requireAppVersion).Post("/driver/uploads", s.apiPrepareUploads)
				r.Post("/driver/push-token", s.apiPushToken)
				r.Post("/driver/diagnostics", asActor(s.idempotent(s.apiDriverDiagnostics)))
			})
		})
		// Everything else: signing in, and the public API.
		r.Group(func(r chi.Router) {
			r.Use(general)
			r.Use(s.decompressBody)
			r.With(s.requireAppVersion, signIn).Post("/driver/login", s.apiDriverLogin)
			r.With(s.requireAppVersion, strict).Post("/driver/pin-reset/request", s.apiPINResetRequest)
			r.With(s.requireAppVersion, strict).Post("/driver/pin-reset/confirm", s.apiPINResetConfirm)
			// The pages customers see, and signing in, for Kiflet/web.
			s.mountCustomerAPI(r, lookup, strict)
			s.mountSessionAPI(r, signIn, lookup, strict)
			s.mountAccountAPI(r, signIn)
			s.mountReportsAPI(r)
			s.mountFleetAPI(r)
			s.mountShipmentsAPI(r)
			s.mountShipmentAPI(r)
			s.mountOverviewAPI(r)
			s.mountSettingsAPI(r)
			s.mountBillingAPI(r)
			s.mountPlatformAPI(r)
			// The public API, for a company's own systems and Kiflet/web.
			s.mountPublicAPI(r)
		})
	})

	// The providers' calls, each checked by the provider's secret or
	// signature; not the API, so not in its specification
	// (docs/architecture.md, section 11).
	r.Route("/api/callbacks", func(r chi.Router) {
		r.Use(general)
		r.Use(s.decompressBody)
		r.Post("/sms/inbound", s.apiSMSInbound)
		r.Post("/sms/status", s.apiSMSStatus)
		// Each payment provider's calls: how a payment went, and for one
		// whose payers pay by reference, the look-ups before it.
		for _, p := range s.svc.Billing.Providers() {
			if c, ok := p.(payments.Callbacks); ok {
				prefix := "/api/callbacks/payments/" + p.Code()
				r.Mount("/payments/"+p.Code(), http.StripPrefix(prefix, c.Handler(s.svc.Billing, s.paymentFail)))
			}
		}
	})

	// Kiflet/web's live updates: the Go dashboard's, at /app/live, with
	// refusals a program can read.
	r.With(general, appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany).Get("/ws", s.live)

	// The dashboard.
	r.Route("/app", func(r chi.Router) {
		r.Use(general)
		r.Use(s.requireStaff)

		r.Get("/account/password", s.passwordPage)
		r.Post("/account/password", s.passwordChange)

		r.Group(func(r chi.Router) {
			r.Use(s.requireCredentialChanged)

			r.Get("/account", s.accountPage)
			r.Post("/account", s.accountUpdate)
			r.Post("/account/verify-email", s.accountVerifyEmail)
			r.Post("/account/alerts", s.accountAlertEmails)
			r.Post("/account/sessions/{id}/revoke", s.sessionRevoke)
			r.Post("/account/sessions/revoke-others", s.sessionRevokeOthers)

			r.Group(func(r chi.Router) {
				r.Use(s.requirePlatformAdmin)
				r.Get("/platform", s.platform)
				r.Post("/platform/tenants/{id}/active", s.platformTenantActive)
				r.Post("/platform/tenants/{id}/trial", s.platformExtendTrial)
				r.Post("/platform/tenants/{id}/offer", s.platformOffer)
				r.Get("/platform/billing", s.platformBilling)
				r.Get("/platform/invoices/{id}", s.platformInvoice)
				r.Post("/platform/invoices/{id}/paid", s.platformMarkPaid)
				r.Post("/platform/invoices/{id}/void", s.platformVoid)
				r.Post("/platform/payments/{id}/refunded", s.platformRefunded)
				r.Get("/platform/tenants/{id}", s.platformTenant)
				r.Post("/platform/tenants/{id}/delete", s.platformTenantDelete)
				r.Get("/platform/support", s.supportInbox)
				r.Get("/platform/support/{id}", s.ticketPage)
				r.Post("/platform/support/{id}/reply", s.ticketReply)
				r.Post("/platform/support/{id}/close", s.ticketClose)
				r.Get("/platform/audit", s.platformAudit)
				r.Get("/platform/health", s.platformHealth)
			})

			// A company's own pages. The platform admin runs the service, not
			// a fleet, and is sent to the platform page instead.
			r.Group(func(r chi.Router) {
				r.Use(s.requireCompanyStaff)

				r.Get("/", s.dashboard)
				r.Get("/live", s.live)
				r.Get("/api/map", s.apiMap)
				r.Get("/api/badge", s.apiBadge)

				r.Get("/shipments", s.shipmentList)
				r.Get("/shipments/new", s.shipmentNew)
				r.Get("/shipments/estimate", s.shipmentEstimate)
				r.Post("/shipments", s.shipmentCreate)
				r.Get("/shipments/import", s.shipmentImportPage)
				r.Post("/shipments/import", s.shipmentImport)
				r.Get("/shipments/import/template.csv", s.shipmentImportTemplate)
				r.Post("/shipments/assign", s.shipmentBulkAssign)
				r.Post("/shipments/views", s.shipmentViewSave)
				r.Post("/shipments/views/{id}/delete", s.shipmentViewDelete)
				r.Get("/shipments/{id}", s.shipmentDetail)
				r.Get("/shipments/{id}/edit", s.shipmentEdit)
				r.Post("/shipments/{id}/edit", s.shipmentUpdate)
				r.Get("/shipments/{id}/waybill", s.shipmentWaybill)
				r.Get("/shipments/{id}/locations.csv", s.shipmentLocationsCSV)
				r.Get("/shipments/{id}/trail", s.shipmentTrail)
				r.Post("/shipments/{id}/assign", s.shipmentAssign)
				r.Post("/shipments/{id}/unassign", s.shipmentUnassign)
				r.Post("/shipments/{id}/status", s.shipmentStatus)
				r.Post("/shipments/{id}/cancel", s.shipmentCancel)
				r.Post("/shipments/{id}/reopen", s.shipmentReopen)
				r.Post("/shipments/{id}/note", s.shipmentNote)
				r.Get("/shipments/{id}/media/{n}", s.shipmentMedia)
				r.Post("/shipments/{id}/pods/{pod}/accept", s.shipmentAcceptPOD)
				r.Post("/shipments/{id}/pods/{pod}/dismiss", s.shipmentDismissPOD)
				r.Get("/shipments/{id}/pods/{pod}/media/{n}", s.shipmentReviewMedia)
				r.Post("/shipments/{id}/documents", s.shipmentDocumentAdd)
				r.Get("/shipments/{id}/documents/{doc}", s.shipmentDocument)
				r.Post("/shipments/{id}/documents/{doc}/delete", s.shipmentDocumentDelete)
				r.Post("/shipments/{id}/charges", s.shipmentChargeAdd)
				r.Post("/shipments/{id}/charges/{charge}/delete", s.shipmentChargeDelete)

				r.Get("/drivers", s.driverList)
				r.Get("/drivers/message", s.broadcastPage)
				r.Post("/drivers/message", s.broadcastSend)
				r.Get("/drivers/{id}", s.driverDetail)
				r.Get("/drivers/{id}/reports/{report}", s.driverReport)
				r.Get("/alerts", s.alertList)
				r.Post("/alerts/{id}/ack", s.alertAck)
				r.Post("/alerts/read", s.alertsRead)
				r.Get("/reports", s.reports)
				r.Get("/vehicles", s.vehicleList)
				r.Get("/vehicles/{id}", s.vehicleDetail)
				r.Get("/help", s.helpList)
				r.Get("/help/new", s.helpNew)
				r.Post("/help", s.helpCreate)
				r.Get("/help/{id}", s.ticketPage)
				r.Post("/help/{id}/reply", s.ticketReply)
				r.Post("/help/{id}/close", s.ticketClose)

				r.Group(func(r chi.Router) {
					r.Use(s.requireFleetManager)
					r.Get("/drivers/new", s.driverNew)
					r.Post("/drivers", s.driverCreate)
					r.Get("/drivers/{id}/edit", s.driverEdit)
					r.Post("/drivers/{id}/edit", s.driverUpdate)
					r.Post("/drivers/{id}/active", s.personActive)
					r.Post("/drivers/{id}/reset", s.personReset)
					r.Post("/drivers/{id}/licence-reminder", s.driverRemind)
					r.Get("/vehicles/new", s.vehicleNew)
					r.Post("/vehicles", s.vehicleCreate)
					r.Get("/vehicles/{id}/edit", s.vehicleEdit)
					r.Post("/vehicles/{id}/edit", s.vehicleUpdate)
				})

				r.Group(func(r chi.Router) {
					r.Use(s.requireAdmin)
					r.Get("/team", s.teamList)
					r.Get("/team/new", s.teamNew)
					r.Post("/team", s.teamCreate)
					r.Get("/team/{id}/edit", s.teamEdit)
					r.Post("/team/{id}/edit", s.teamUpdate)
					r.Post("/team/{id}/active", s.personActive)
					r.Post("/team/{id}/reset", s.personReset)
					r.Get("/settings", s.settingsPage)
					r.Post("/settings", s.settingsUpdate)
					r.Post("/alerts/rules", s.alertRulesUpdate)
					r.Get("/alerts/recipients", s.alertRecipients)
					r.Post("/alerts/recipients", s.alertRecipientsUpdate)
					r.Get("/billing", s.billingPage)
					r.Post("/billing/plan", s.billingChoose)
					r.Post("/billing/cancel", s.billingCancel)
					r.Post("/billing/resume", s.billingResume)
					r.Get("/billing/invoices/{id}", s.invoicePage)
					r.Post("/billing/invoices/{id}/pay", s.invoicePay)
					r.Get("/billing/payments/{id}", s.paymentPage)
					r.Get("/settings/api", s.apiKeysPage)
					r.Post("/settings/api", s.apiKeyCreate)
					r.Post("/settings/api/{id}/revoke", s.apiKeyRevoke)
					r.Get("/settings/webhooks", s.webhooksPage)
					r.Post("/settings/webhooks", s.webhookCreate)
					r.Get("/settings/webhooks/{id}", s.webhookPage)
					r.Post("/settings/webhooks/{id}", s.webhookUpdate)
					r.Post("/settings/webhooks/{id}/{action:pause|resume|secret|test|delete}", s.webhookAction)
					r.Post("/settings/webhooks/{id}/deliveries/{delivery}/resend", s.webhookResend)
					r.Get("/settings/sms", s.smsLog)
					r.Post("/settings/sms/simulate", s.smsSimulate)
					r.Get("/audit", s.auditLog)
					r.Post("/settings/export", s.exportData)
					r.Post("/drivers/{id}/anonymise", s.personAnonymise)
					r.Post("/team/{id}/anonymise", s.personAnonymise)
				})
			})
		})
	})

	r.NotFound(s.notFound)
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	})
	return r
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("ok"))
}

// readyz reports whether the database is reachable, for load balancers.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("ready"))
}

func (s *Server) robots(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /app/\nDisallow: /track/\nDisallow: /c/\nDisallow: /api/\n"))
}

func (s *Server) favicon(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/static/icon.svg", http.StatusMovedPermanently)
}
