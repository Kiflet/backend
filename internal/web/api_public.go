package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The public API (FR-046): a company's own systems booking and following
// its shipments with an API key. Every handler goes through the services
// the dashboard uses, as the key's Actor, so the rules are the same and the
// history says which integration did what. static/openapi.json describes
// it, and a test holds the two together.

// apiRequestsPerMinute is each key's allowance (AC-046.3).
const apiRequestsPerMinute = 300

type apiRoute struct {
	Method, Path string
	Handler      func(*Server) http.HandlerFunc
}

// publicAPI is every route of the public API, under /api/v1.
var publicAPI = []apiRoute{
	{http.MethodGet, "/shipments", func(s *Server) http.HandlerFunc {
		return apihttp.ReadablePages(http.HandlerFunc(s.ops.ListShipments)).ServeHTTP
	}},
	{http.MethodPost, "/shipments", func(s *Server) http.HandlerFunc { return s.replays.Once(s.ops.CreateShipment) }},
	{http.MethodGet, "/shipments/{ref}", func(s *Server) http.HandlerFunc { return s.ops.GetShipment }},
	{http.MethodPatch, "/shipments/{ref}", func(s *Server) http.HandlerFunc { return s.ops.UpdateShipment }},
	{http.MethodPost, "/shipments/{ref}/assign", func(s *Server) http.HandlerFunc { return s.ops.AssignShipment }},
	{http.MethodPost, "/shipments/{ref}/cancel", func(s *Server) http.HandlerFunc { return s.ops.CancelShipment }},
	{http.MethodGet, "/shipments/{ref}/events", func(s *Server) http.HandlerFunc { return s.ops.ShipmentEvents }},
	{http.MethodGet, "/drivers", func(s *Server) http.HandlerFunc { return s.apiDriverList }},
}

// mountPublicAPI adds the public API's routes to the /api/v1 router.
func (s *Server) mountPublicAPI(r chi.Router) {
	r.Get("/openapi.json", s.apiSpec)
	perKey := s.limit("api_key", apiRequestsPerMinute, func(r *http.Request) (string, error) {
		sum := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		return hex.EncodeToString(sum[:8]), nil
	})
	r.Group(func(r chi.Router) {
		r.Use(s.requireCaller(perKey))
		for _, route := range publicAPI {
			r.Method(route.Method, route.Path, route.Handler(s))
		}
	})
}

func (s *Server) apiSpec(w http.ResponseWriter, _ *http.Request) {
	b, err := embedded.ReadFile("static/openapi.json")
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(b)
}

// requireAPIKey authenticates a request by its API key.
func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, apihttp.MaxBody)
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a, err := s.svc.API.Authenticate(r.Context(), strings.TrimSpace(key), clientInfo(r))
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(database.ForCompany(identity.WithActor(r.Context(), a), a.TenantID)))
	})
}

func apiActor(r *http.Request) service.Actor {
	return identity.ActorFrom(r.Context())
}

// ---------------------------------------------------------------------------
// What the API sends and takes
// ---------------------------------------------------------------------------

type (
	apiShipment = shipments.JSON
	apiEvent    = shipments.EventJSON
)

func (s *Server) toAPIShipment(r *http.Request, sh shipments.Shipment) apiShipment {
	return shipments.AsJSON(sh, s.cfg.PublicURL, apiLang(r))
}

// apiLang is the language of the API's labels: Accept-Language's, or
// English.
func apiLang(r *http.Request) string {
	if l := text.Accept(r.Header.Get("Accept-Language")); l != "" {
		return l
	}
	return text.English
}

// ---------------------------------------------------------------------------
// Shipments
// ---------------------------------------------------------------------------

// apiFind loads the shipment a path names, by tracking number or by ID.
func (s *Server) apiFind(r *http.Request) (shipments.Shipment, error) {
	ref := chi.URLParam(r, "ref")
	if id, err := parseID(ref); err == nil {
		return s.svc.Shipments.Get(r.Context(), apiActor(r).TenantID, id)
	}
	return s.svc.Shipments.ByNumber(r.Context(), apiActor(r).TenantID, ref)
}

// ---------------------------------------------------------------------------
// Drivers
// ---------------------------------------------------------------------------

type apiDriver struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Phone           string     `json:"phone"`
	Active          bool       `json:"active"`
	VehiclePlate    string     `json:"vehicle_plate"`
	ActiveShipments int64      `json:"active_shipments"`
	LastSyncAt      *time.Time `json:"last_sync_at"`
}

func (s *Server) apiDriverList(w http.ResponseWriter, r *http.Request) {
	drivers, err := s.svc.Fleet.Drivers(r.Context(), s.pool, apiActor(r).TenantID, fleetapp.DriverFilter{
		ActiveOnly: r.URL.Query().Get("active") != "false", Search: r.URL.Query().Get("q"),
	})
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	data := make([]apiDriver, len(drivers))
	for i, d := range drivers {
		data[i] = apiDriver{
			ID: d.ID.String(), Name: d.Name, Phone: deref(d.Phone), Active: d.Active,
			ActiveShipments: d.Loads, LastSyncAt: utc(d.LastSyncAt()),
		}
		if d.Vehicle != nil {
			data[i].VehiclePlate = d.Vehicle.Plate
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}
