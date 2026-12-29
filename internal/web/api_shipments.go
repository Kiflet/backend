package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the shipments page, the booking form and the import,
// for Kiflet/web (docs/migration.md, phase 4, wave 5). Booking one, editing
// it and its moves are the public API's operations, which take the
// dashboard's session too (requireCaller).

func (s *Server) mountShipmentsAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/shipments/board", s.apiShipmentBoard)
		r.Get("/shipments.csv", s.apiShipmentsCSV)
		r.Get("/shipments/filters", s.apiShipmentFilters)
		r.Get("/shipments/options", s.ops.GetShipmentOptions)
		r.Get("/estimate", s.ops.GetEstimate)
		r.Post("/shipments/assign", asStaff(s.ops.AssignShipments))
		r.Get("/shipments/import", s.ops.GetImportGuide)
		r.Get("/shipments/import/template.csv", s.ops.DownloadImportTemplate)
		r.Post("/shipments/import", importBody(s.ops.CheckImport))
		r.Post("/shipments/import/confirm", asStaff(importBody(s.replays.Once(s.ops.ConfirmImport))))
		r.Get("/views", s.apiViews)
		r.Post("/views", s.apiSaveView)
		r.Delete("/views/{id}", s.apiDeleteView)
	})
}

// requireCaller lets in a company's own system with its API key, or someone
// signed in to the dashboard (docs/architecture.md, section 11, "Who may
// call what"). A request with an Authorization header is known by it alone.
// perKey limits a key's requests.
func (s *Server) requireCaller(perKey func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		system := perKey(s.requireAPIKey(next))
		person := s.requireSession(s.requireOwnPassword(s.requireCompany(asStaff(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, apihttp.MaxBody)
			next.ServeHTTP(w, r)
		}))))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie(identityhttp.CookieName); err == nil && r.Header.Get("Authorization") == "" {
				person.ServeHTTP(w, r)
				return
			}
			system.ServeHTTP(w, r)
		})
	}
}

// askedShipments is the list a request asks for. A filter it can't read is
// refused, not passed over: everyone's shipments would pass for the ones
// asked for.
func (s *Server) askedShipments(r *http.Request) (service.ShipmentFilter, error) {
	q := r.URL.Query()
	bad := func(field, message string) (service.ShipmentFilter, error) {
		return service.ShipmentFilter{}, &service.Error{Kind: service.KindInvalid, Field: field, Message: message}
	}
	if _, err := askedTab(r, domain.Tabs); err != nil {
		return service.ShipmentFilter{}, err
	}
	for _, st := range q["status"] {
		if !model.IsValidStatus(st) {
			return bad("status", "Unknown status "+strconv.Quote(st)+".")
		}
	}
	for _, name := range []string{"driver", "vehicle"} {
		if v := q.Get(name); v != "" {
			if _, err := parseID(v); err != nil {
				return bad(name, "Choose one of your "+name+"s.")
			}
		}
	}
	for _, name := range []string{"from", "to"} {
		if v := q.Get(name); v != "" && s.parseDate(v, false) == nil {
			return bad(name, "Write the day as 2026-11-20.")
		}
	}
	if v := q.Get("priority"); v != "" && !slices.Contains(model.Priorities, v) {
		return bad("priority", "Choose a priority.")
	}
	if v := q.Get("sort"); v != "" && !slices.Contains(service.ShipmentSorts, v) {
		return bad("sort", "The list can't be sorted by "+strconv.Quote(v)+".")
	}
	f := s.shipmentFilter(q)
	f.Page, f.PerPage = askedPage(r)
	return f, nil
}

func (s *Server) apiShipmentBoard(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	f, err := s.askedShipments(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	rows, total, err := s.svc.Shipments.List(r.Context(), p.TenantID, f)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	counts, err := s.svc.Shipments.StatusCounts(r.Context(), p.TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	progress, err := s.progress(r.Context(), p.TenantID, rows)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ShipmentBoard{
		Tabs: apihttp.Tabs(text.KindShipmentTab, domain.Tabs, tabCounts(counts)), Shipments: make([]api.BoardShipment, len(rows)),
		Page: f.Page, PerPage: f.PerPage, Total: int(total), Actions: []string{},
	}
	now := time.Now()
	readOnly := service.StandingOf(p, now).ReadOnly()
	for i, row := range rows {
		out.Shipments[i] = s.boardShipment(row, progress[row.Shipment.ID.String()], readOnly, now)
	}
	// Read-only, a company books nothing and assigns no waiting load.
	if !readOnly {
		out.Actions = append(out.Actions, "book", "import", "assign")
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) boardShipment(row db.ListShipmentsRow, progress *int, readOnly bool, now time.Time) api.BoardShipment {
	sh := shipments.Shipment(row.Shipment)
	out := api.BoardShipment{
		Id: sh.ID, TrackingNumber: sh.TrackingNumber, Status: officeCode(text.KindStatus, sh.Status), Priority: officeCode(text.KindPriority, sh.Priority),
		Origin: api.BoardPlace{Town: sh.OriginCity, Address: sh.OriginAddress}, Destination: api.BoardPlace{Town: sh.DestinationCity, Address: sh.DestinationAddress},
		Customer: api.Party{Name: sh.CustomerName, Phone: sh.CustomerPhone}, Vehicle: vehicleRef(database.OrZero(sh.VehicleID), deref(row.VehiclePlate)),
		Cargo:    api.BoardCargo{Description: deref(sh.CargoDescription), WeightKg: toFloat(sh.CargoWeight), Unit: deref(sh.CargoUnit)},
		Progress: progress, Due: utc(sh.EstimatedDelivery), DeliveredAt: utc(sh.ActualDelivery), CreatedAt: sh.CreatedAt.UTC(),
		Late:        late(sh, now),
		TrackingUrl: s.cfg.PublicURL + "/track/" + sh.TrackingNumber, Actions: officeActions(sh, readOnly),
	}
	if n := intOf(sh.CargoPieces); n != nil {
		out.Cargo.Pieces = *n
	}
	if sh.StatusReason != nil {
		reason := officeCode(text.KindReason, *sh.StatusReason)
		out.StatusReason = &reason
	}
	if sh.ConsigneePhone != nil {
		out.Receiver = &api.Party{Name: deref(sh.ConsigneeName), Phone: *sh.ConsigneePhone}
	}
	if sh.DriverID != nil {
		out.Driver = &api.BoardDriver{
			Id: *sh.DriverID, Name: deref(row.DriverName), Connection: connection(row.DriverLastSync), LastSyncAt: utc(row.DriverLastSync),
		}
	}
	return out
}

func (s *Server) apiShipmentsCSV(w http.ResponseWriter, r *http.Request) {
	f, err := s.askedShipments(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.shipmentCSV(w, r, f)
}

func (s *Server) apiShipmentFilters(w http.ResponseWriter, r *http.Request) {
	tenant := principal(r).TenantID
	drivers, err := s.svc.Fleet.Drivers(r.Context(), s.pool, tenant, fleetapp.DriverFilter{})
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	vehicles, err := s.svc.Fleet.All(r.Context(), s.pool, tenant)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ShipmentFilters{
		Statuses: apihttp.Codes(text.KindStatus, model.AllStatuses), Priorities: apihttp.Codes(text.KindPriority, model.Priorities),
		Drivers: make([]api.DriverFilter, len(drivers)), Vehicles: make([]api.VehicleRef, len(vehicles)), Towns: apihttp.Towns(),
	}
	for i, d := range drivers {
		out.Drivers[i] = api.DriverFilter{Id: d.ID, Name: d.Name, Active: d.Active}
	}
	for i, v := range vehicles {
		out.Vehicles[i] = api.VehicleRef{Id: v.ID, Plate: v.Plate}
	}
	writeJSON(w, http.StatusOK, out)
}

// importBody bounds an import's body: the file.
func importBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxImportBytes)
		next(w, r)
	}
}

// ---------------------------------------------------------------------------
// Saved views
// ---------------------------------------------------------------------------

func savedViewJSON(f db.SavedFilter) api.SavedView {
	return api.SavedView{Id: f.ID, Name: f.Name, Query: f.Query}
}

func (s *Server) apiViews(w http.ResponseWriter, r *http.Request) {
	saved, err := s.svc.Shipments.SavedFilters(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.SavedViews{Views: make([]api.SavedView, len(saved))}
	for i, f := range saved {
		out.Views[i] = savedViewJSON(f)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiSaveView(w http.ResponseWriter, r *http.Request) {
	var in api.NewView
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	query, err := url.ParseQuery(strings.TrimPrefix(in.Query, "?"))
	if err != nil {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "query", Message: "Send the page's query string."})
		return
	}
	f, err := s.svc.Shipments.SaveFilter(r.Context(), principal(r), in.Name, viewQuery(query))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, savedViewJSON(f))
}

func (s *Server) apiDeleteView(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	if err := s.svc.Shipments.DeleteFilter(r.Context(), principal(r), id); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
