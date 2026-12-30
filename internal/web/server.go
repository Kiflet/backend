// Package web is the HTTP interface: the API (api/openapi/v1.yaml), the live
// socket and the driver app. The pages people see are Kiflet/web's.
package web

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	gorillaws "github.com/gorilla/websocket"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/alerts"
	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/websocket"
)

//go:embed static
var embedded embed.FS

// Server holds what the handlers need.
type Server struct {
	cfg     *config.Config
	svc     *service.Services
	log     *slog.Logger
	hub     *websocket.Hub
	pool    *database.Pool
	assets  fs.FS
	version string
	// driverBuild is the driver app's version, served as
	// /driver/build.json (driver.go). Nil with DEV_RELOAD, which works it
	// out on each request.
	driverBuild []byte
	upgrader    gorillaws.Upgrader
	mockSMS     bool
	mockMail    bool
	started     time.Time
	// redis, when set, keeps the request limits' counts, shared by every
	// instance.
	redis redis.UniversalClient
	// replays has a create run once for each Idempotency-Key.
	replays apihttp.Replays
	// ops are the operations of the modules rewritten so far.
	ops *api.ServerInterfaceWrapper
	// noted notes when a driver app's request arrived and which app sent it.
	noted func(http.HandlerFunc) http.HandlerFunc
	board Board
	// whereabouts says where the drivers are, for the overview.
	whereabouts Whereabouts
	// alerts are what the office is told of, for the overview.
	alerts Alerts
	texts  TextCallbacks
	keys   Keys
	// payments answer the payment providers' calls, and simulator plays the providers; nil
	// unless payments are simulated.
	payments  map[string]http.Handler
	simulator *billinghttp.Simulator
	// operator is what the platform's operator does about a company's plan, and usage what
	// it uses, for the company's page there.
	operator  Operator
	usage     Usage
	companies Companies
	questions Questions
	sessions  Sessions
	access    Access
	cookies   identityhttp.Cookies
}

// Sessions say who is signed in (identity/app.Sessions).
type Sessions interface {
	Authenticate(ctx context.Context, token string, kind identity.SessionKind) (*identity.Principal, error)
	Active(ctx context.Context, id uuid.UUID) (bool, error)
}

// Board is the list of loads (shipments/app.Board), of which the overview shows
// the first.
type Board interface {
	List(ctx context.Context, tenantID uuid.UUID, f shipmentsapp.Filter, page, length int) ([]shipmentsapp.Listed, int, error)
	Counts(ctx context.Context, tenantID uuid.UUID) (map[string]int, error)
}

// Alerts are what a company's office is told of (alerts/app.Inbox).
type Alerts interface {
	// Open are the newest of its open alerts, and how many there are in all.
	Open(ctx context.Context, tenantID uuid.UUID, most int) ([]alerts.Listed, int, error)
}

// Whereabouts say where a company's drivers were last seen, by their IDs
// (tracking/app.Map).
type Whereabouts interface {
	LastPositions(ctx context.Context, tenantID uuid.UUID) (map[uuid.UUID]fleet.Position, error)
}

// Access gives someone a PIN or a password to sign in with once
// (identity/app.Access). What is answered is still made with their page.
type Access interface {
	GiveTemporary(ctx context.Context, by identity.Actor, id uuid.UUID) (identity.Temporary, error)
}

// Companies are what the operator does to a company (tenancy/app.Companies),
// whose page is still made of billing's parts too.
type Companies interface {
	SetActive(ctx context.Context, by identity.Actor, id uuid.UUID, active bool) error
}

// Operator is what the platform's operator does about what a company pays
// (billing/app.Operator).
type Operator interface {
	InvoicesOf(ctx context.Context, by identity.Actor, company uuid.UUID) ([]billing.Invoice, error)
	ExtendTrial(ctx context.Context, by identity.Actor, company uuid.UUID, days int) error
	SetOffer(ctx context.Context, by identity.Actor, company uuid.UUID, terms billing.Offer) error
	WithdrawOffer(ctx context.Context, by identity.Actor, company uuid.UUID) error
}

// Usage is what a company uses of its plan (billing/app.Usage).
type Usage interface {
	Of(ctx context.Context, company uuid.UUID) (billingapp.Used, error)
}

// Questions are what the companies ask Kiflet (support/http.Handler).
type Questions interface {
	Of(ctx context.Context, tenantID uuid.UUID) ([]api.TicketSummary, error)
}

// Keys say which company's own system is asking (integrations/app.Keys).
type Keys interface {
	Authenticate(ctx context.Context, key string, from identity.ClientInfo) (identity.Actor, error)
}

// TextCallbacks answer the SMS provider's calls (notify/http.Callbacks).
type TextCallbacks interface {
	Received(w http.ResponseWriter, r *http.Request)
	Reported(w http.ResponseWriter, r *http.Request)
}

// Modules is what the server serves of the modules rewritten so far.
type Modules struct {
	Operations *api.ServerInterfaceWrapper
	// Noted goes before the driver's sync and reports (driversync/http.Handler).
	Noted       func(http.HandlerFunc) http.HandlerFunc
	Board       Board
	Whereabouts Whereabouts
	Alerts      Alerts
	Texts       TextCallbacks
	Keys        Keys
	// Payments answer the payment providers' calls, by the provider's code, and Simulator
	// plays the providers; nil unless payments are simulated (billing/http).
	Payments  map[string]http.Handler
	Simulator *billinghttp.Simulator
	Operator  Operator
	Usage     Usage
	Companies Companies
	Questions Questions
	Sessions  Sessions
	Access    Access
	Cookies   identityhttp.Cookies
}

// openAssets are the static files: those built in, or with reload those on the disk.
func openAssets(reload bool) (fs.FS, error) {
	var root fs.FS = embedded
	if reload {
		root = os.DirFS("internal/web")
	}
	return fs.Sub(root, "static")
}

// Version is the version that this server says it is, by its static files.
func Version(reload bool) (string, error) {
	assets, err := openAssets(reload)
	if err != nil {
		return "", err
	}
	return assetVersion(assets), nil
}

// New builds the server.
// rdb, when not nil, shares the request limits between instances.
func New(cfg *config.Config, svc *service.Services, pool *database.Pool, hub *websocket.Hub, rdb redis.UniversalClient, modules Modules, log *slog.Logger) (*Server, error) {
	assets, err := openAssets(cfg.HTTP.DevReload)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, svc: svc, log: log, hub: hub, pool: pool, assets: assets, started: time.Now(), redis: rdb,
		replays: apihttp.NewReplays(svc.Idempotency, log),
		ops:     modules.Operations, noted: modules.Noted, board: modules.Board, whereabouts: modules.Whereabouts, alerts: modules.Alerts, texts: modules.Texts, keys: modules.Keys, companies: modules.Companies, questions: modules.Questions,
		payments: modules.Payments, simulator: modules.Simulator, operator: modules.Operator, usage: modules.Usage,
		sessions: modules.Sessions, access: modules.Access, cookies: modules.Cookies,
		mockSMS: cfg.SMS.Provider == config.Mock, mockMail: cfg.Mail.Provider == config.Mock,
	}
	if cfg.Storage.Type == "local" {
		dir := cfg.Storage.Path
		metrics.WatchDisk(func() float64 {
			free, total, err := diskSpace(dir)
			if err != nil || total == 0 {
				return math.NaN()
			}
			return float64(free) / float64(total)
		})
	}
	s.version = assetVersion(assets)
	if !cfg.HTTP.DevReload {
		if s.driverBuild, err = driverBuild(assets); err != nil {
			return nil, err
		}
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
	if s.cfg.Monitoring.MetricsToken != "" {
		r.With(s.requireMetricsToken).Handle("/metrics", promhttp.Handler())
	}
	return r
}

// Handler is the complete HTTP interface.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(s.client)
	r.Use(s.everyCompany)
	r.Use(requestID)
	r.Use(s.recoverer)
	r.Use(s.logRequests)
	r.Use(s.securityHeaders)

	r.Use(crossOrigin)

	r.Get("/healthz", s.healthz)
	r.Get("/readyz", s.readyz)
	if s.cfg.Monitoring.MetricsToken != "" {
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
	if n := s.cfg.HTTP.DriverAPIPerAddress; n > 0 {
		driverAddress = s.limit("driver_address", n, ipKey)
	}

	// Stand in for the providers' side while payments are simulated: a
	// checkout page, and CBE Birr's app and servers.
	if play := s.simulator; play != nil {
		r.Group(func(r chi.Router) {
			r.Use(general, lookup)
			r.Get("/dev/payments/{reference}", play.Checkout)
			r.Post("/dev/payments/{reference}", play.Answer)
			r.Get("/dev/cbebirr", play.CBEBirr)
			r.Post("/dev/cbebirr", play.CBEBirr)
		})
	}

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
			r.Get("/driver/config", s.ops.GetDriverConfig)
			// A file PUT to the API's own upload URL, which is signed; the
			// app sends no token with it, as with a presigned one.
			r.Put("/driver/uploads/{id}", s.ops.DriverUploadFile)
			r.Group(func(r chi.Router) {
				r.Use(perDriver, s.decompressBody, s.requireDriver)
				r.Post("/driver/logout", asActor(s.ops.DriverSignOut))
				r.With(s.requireAppVersion).Post("/driver/pin", asActor(s.ops.ChangeDriverPIN))
				r.With(s.requireAppVersion).Post("/driver/sync", s.noted(asActor(s.ops.DriverSync)))
				r.With(s.requireAppVersion).Post("/driver/uploads", asActor(s.ops.DriverPrepareUploads))
				r.Post("/driver/push-token", s.ops.RegisterPushToken)
				r.Post("/driver/diagnostics", s.noted(asActor(s.replays.Once(s.ops.SendDriverDiagnostics))))
			})
		})
		// Everything else: signing in, and the public API.
		r.Group(func(r chi.Router) {
			r.Use(general)
			r.Use(s.decompressBody)
			r.With(s.requireAppVersion, signIn).Post("/driver/login", s.ops.DriverSignIn)
			r.With(s.requireAppVersion, strict).Post("/driver/pin-reset/request", s.ops.RequestDriverPINReset)
			r.With(s.requireAppVersion, strict).Post("/driver/pin-reset/confirm", s.ops.ConfirmDriverPINReset)
			// What customers' pages and signing in ask, for Kiflet/web.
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
		r.Post("/sms/inbound", s.texts.Received)
		r.Post("/sms/status", s.texts.Reported)
		// Each payment provider's calls: how a payment went, and for one
		// whose payers pay by reference, the look-ups before it.
		for provider, calls := range s.payments {
			at := "/payments/" + provider
			r.Mount(at, http.StripPrefix("/api/callbacks"+at, calls))
		}
	})

	// Kiflet/web's live updates.
	r.With(general, appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany).Get("/ws", s.live)

	r.NotFound(notFound)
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
