package web

import (
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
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
		r.Get("/shipments/options", s.apiShipmentOptions)
		r.Get("/estimate", s.apiEstimate)
		r.Post("/shipments/assign", s.apiAssignShipments)
		r.Get("/shipments/import", s.apiImportGuide)
		r.Get("/shipments/import/template.csv", s.shipmentImportTemplate)
		r.Post("/shipments/import", s.apiImportCheck)
		r.Post("/shipments/import/confirm", asStaff(importBody(s.replays.Once(s.apiImportConfirm))))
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
			r.Body = http.MaxBytesReader(w, r.Body, maxAPIBody)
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

func (s *Server) apiShipmentOptions(w http.ResponseWriter, r *http.Request) {
	tenant, err := s.svc.Tenants.Get(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	var keep uuid.UUID // who has the shipment already
	if v := r.URL.Query().Get("shipment"); v != "" {
		id, err := parseID(v)
		if err != nil {
			s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "shipment", Message: "Send the shipment's ID."})
			return
		}
		sh, err := s.svc.Shipments.Get(r.Context(), tenant.ID, id)
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		keep = database.OrZero(sh.DriverID)
	}
	drivers, err := s.svc.Shipments.Choices(r.Context(), tenant, keep)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	vehicles, err := s.svc.Fleet.InService(r.Context(), s.pool, tenant.ID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ShipmentOptions{
		Drivers: make([]api.DriverChoice, len(drivers)), Vehicles: make([]api.VehicleChoice, len(vehicles)),
		Priorities: apihttp.Codes(text.KindPriority, model.Priorities), OfficeTown: tenant.RegionCity, TextsCustomer: tenant.SmsOnCreated,
	}
	out.Towns = apihttp.Towns()
	if n := int(tenant.MaxActivePerDriver); n > 0 {
		out.MostLoads = &n
	}
	for i, d := range drivers {
		out.Drivers[i] = api.DriverChoice{Id: d.ID, Name: d.Name, ActiveLoads: int(d.Loads)}
		if d.Vehicle != nil {
			out.Drivers[i].VehicleId = &d.Vehicle.ID
		}
		if d.CannotTake != "" {
			why := officeCode(text.KindCannotTake, d.CannotTake)
			out.Drivers[i].DisabledReason = &why
		}
	}
	for i, v := range vehicles {
		out.Vehicles[i] = api.VehicleChoice{Id: v.ID, Plate: v.Plate, Type: vehicleType(v.Type)}
		if v.CapacityKg > 0 {
			out.Vehicles[i].CapacityKg = &v.CapacityKg
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiEstimate(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bad := map[string]string{}
	for _, name := range []string{"from", "to"} {
		if _, ok := geo.Lookup(q.Get(name)); !ok {
			bad[name] = "Choose a town from the list."
		}
	}
	var leaves time.Time
	if v := q.Get("pickup"); v != "" {
		var err error
		if leaves, err = time.Parse(time.RFC3339, v); err != nil {
			bad["pickup"] = "Write pickup as 2026-11-20T08:00:00+03:00."
		}
	}
	if len(bad) > 0 {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Message: "The estimate needs two towns.", Fields: bad})
		return
	}
	est, _, err := s.svc.Shipments.Estimate(r.Context(), principal(r).TenantID, q.Get("from"), q.Get("to"), leaves)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.Estimate{RoadKm: est.RoadKM, Hours: est.Hours, LeavesAt: est.Start.UTC(), ArrivesAt: est.Arrive.UTC(), FromHistory: est.FromHistory})
}

func (s *Server) apiAssignShipments(w http.ResponseWriter, r *http.Request) {
	var in api.AssignMany
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	driver, vehicle := "", ""
	if in.DriverId != (api.AssignMany{}).DriverId {
		driver = in.DriverId.String()
	}
	if in.VehicleId != nil {
		vehicle = in.VehicleId.String()
	}
	res, err := s.svc.Shipments.AssignMany(r.Context(), actor(r), in.ShipmentIds, driver, vehicle)
	if err != nil {
		s.apiError(w, r, renameFields(err, map[string]string{"id": "shipment_ids"}))
		return
	}
	out := api.AssignedMany{Shipments: make([]api.AssignedOne, len(res))}
	for i, o := range res {
		out.Shipments[i] = api.AssignedOne{Id: o.ID}
		if o.TrackingNumber != "" {
			out.Shipments[i].TrackingNumber = &o.TrackingNumber
		}
		if o.Err == nil {
			out.Assigned++
		} else {
			out.Shipments[i].Error = &api.AssignRefusal{Code: o.Err.APICode(), Message: o.Err.Message}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------------------
// Booking from a file
// ---------------------------------------------------------------------------

func (s *Server) apiImportGuide(w http.ResponseWriter, r *http.Request) {
	tenant, err := s.svc.Tenants.Get(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ImportGuide{Columns: make([]api.ImportColumn, len(service.ImportColumns)), MaxRows: service.MaxImportRows, TextsCustomer: tenant.SmsOnCreated}
	for i, c := range service.ImportColumns {
		out.Columns[i] = api.ImportColumn{Name: c.Name, Required: c.Required, Help: c.Help}
	}
	writeJSON(w, http.StatusOK, out)
}

// importBody bounds an import's body: the file.
func importBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, service.MaxImportBytes)
		next(w, r)
	}
}

// readImport reads the file a request sends and checks its rows.
func (s *Server) readImport(r *http.Request) (*service.Import, error) {
	file, err := io.ReadAll(r.Body)
	if apihttp.TooLarge(err) {
		return nil, &service.Error{Kind: service.KindTooLarge, Message: "That file is too large. An import holds at most " + strconv.Itoa(service.MaxImportRows) + " shipments."}
	}
	if err != nil {
		return nil, &service.Error{Kind: service.KindInvalid, Message: "The request body could not be read."}
	}
	if len(file) == 0 {
		return nil, &service.Error{Kind: service.KindInvalid, Field: "file", Message: "Choose a CSV file."}
	}
	return s.svc.Shipments.ReadImport(file)
}

func (s *Server) apiImportCheck(w http.ResponseWriter, r *http.Request) {
	importBody(func(w http.ResponseWriter, r *http.Request) {
		im, err := s.readImport(r)
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		out := api.ImportCheck{Rows: make([]api.ImportLine, len(im.Rows)), Bad: im.Bad, IgnoredColumns: append([]string{}, im.Ignored...)}
		for i, row := range im.Rows {
			in := row.Input
			line := api.ImportLine{
				Line: row.Line, Origin: in.OriginCity, Destination: in.DestinationCity, DestinationAddress: in.DestinationAddress,
				Customer: in.CustomerName, CustomerPhone: in.CustomerPhone, Receiver: in.ConsigneeName, ReceiverPhone: in.ConsigneePhone,
				Cargo: in.CargoDescription, WeightKg: in.CargoWeightKg, Problems: make([]api.ImportProblem, len(row.Problems)),
			}
			if in.PlannedPickup != nil {
				line.PlannedPickup = utcSet(*in.PlannedPickup)
			}
			for j, p := range row.Problems {
				line.Problems[j].Message = p.Message
				if p.Column != "" {
					line.Problems[j].Column = &p.Column
				}
			}
			out.Rows[i] = line
		}
		writeJSON(w, http.StatusOK, out)
	})(w, r)
}

func (s *Server) apiImportConfirm(w http.ResponseWriter, r *http.Request) {
	im, err := s.readImport(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	if im.Bad > 0 {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "file", Message: "Some rows can't be booked. Check the file, correct them and send it again."})
		return
	}
	booked, err := s.svc.Shipments.BookImport(r.Context(), actor(r), im)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ImportBooked{Booked: len(booked), Shipments: make([]api.ShipmentRef, len(booked))}
	for i, sh := range booked {
		out.Shipments[i] = api.ShipmentRef{Id: sh.ID, TrackingNumber: sh.TrackingNumber}
	}
	writeJSON(w, http.StatusCreated, out)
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

func (s *Server) shipmentImportTemplate(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="shipments-import.csv"`)
	_, _ = w.Write(service.ImportTemplate())
}
