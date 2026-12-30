package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	fleetroot "github.com/kiflet/backend/internal/modules/fleet"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	shipmentshttp "github.com/kiflet/backend/internal/modules/shipments/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the overview and its map, for Kiflet/web
// (docs/migration.md, phase 4, wave 6).

// What the overview shows of each of its lists.
const (
	overviewAlerts   = 4
	overviewRows     = 8
	overviewActivity = 20
	overviewFree     = 8
)

func (s *Server) mountOverviewAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/overview", s.apiOverview)
		r.Get("/map/fleet", s.apiFleetMap)
	})
}

func (s *Server) apiOverview(w http.ResponseWriter, r *http.Request) {
	out, err := s.overview(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) overview(r *http.Request) (*api.Overview, error) {
	ctx, p, now := r.Context(), principal(r), time.Now()
	tab := r.URL.Query().Get("board")
	if tab == "" {
		tab = domain.Boards[0]
	}
	if !slices.Contains(domain.Boards, tab) {
		return nil, &service.Error{Kind: service.KindInvalid, Field: "board", Message: "Choose one of the board's tabs."}
	}
	tenant, err := s.svc.Tenants.Get(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	counts, err := s.board.Counts(ctx, tenant.ID)
	if err != nil {
		return nil, err
	}
	delivered, err := s.svc.Shipments.DeliveredSince(ctx, tenant.ID, s.svc.Alerts.TodayStart())
	if err != nil {
		return nil, err
	}
	alerts, open, err := s.svc.Alerts.List(ctx, tenant.ID, service.AlertFilter{OpenOnly: true, PerPage: overviewAlerts})
	if err != nil {
		return nil, err
	}
	activity, err := s.svc.Shipments.Activity(ctx, tenant.ID, overviewActivity)
	if err != nil {
		return nil, err
	}
	drivers, err := s.svc.Fleet.Drivers(ctx, s.pool, tenant.ID, fleetapp.DriverFilter{})
	if err != nil {
		return nil, err
	}
	pins, err := s.svc.Tracking.Drivers(ctx, tenant.ID)
	if err != nil {
		return nil, err
	}
	vehicles, err := s.svc.Fleet.CountInService(ctx, s.pool, tenant.ID)
	if err != nil {
		return nil, err
	}

	in := func(statuses []string) (n int) {
		for _, st := range statuses {
			n += counts[st]
		}
		return n
	}
	out := &api.Overview{
		Figures: api.OverviewFigures{
			Active: in(domain.TabStatuses("active")), OnTheRoad: in(model.OnRoadStatuses), Attention: in(domain.TabStatuses("attention")),
			Waiting: in(domain.TabStatuses("pending")), DeliveredToday: int(delivered),
		},
		Alerts: make([]api.Alert, len(alerts)), OpenAlerts: int(open), Activity: make([]api.ActivityItem, len(activity)), FreeDrivers: []api.FreeDriver{},
	}
	names := make(map[uuid.UUID]string, len(drivers))
	free, today := []fleet.ListedDriver{}, s.svc.Shipments.Today()
	for _, d := range drivers {
		names[d.ID] = d.Name
		if d.Active {
			out.Figures.Drivers++
		}
		if !d.OnDuty {
			continue
		}
		out.Figures.OnDuty++
		if d.Loads == 0 && fleet.StateOn(d.LicenceUntil, today) != fleet.PaperLapsed {
			free = append(free, d)
		}
	}
	slices.SortStableFunc(free, func(a, b fleet.ListedDriver) int {
		return database.OrZero(b.LastSyncAt()).Compare(database.OrZero(a.LastSyncAt()))
	})
	out.FreeDriverCount = len(free)
	at := service.PinsByDriver(pins)
	for _, d := range free[:min(len(free), overviewFree)] {
		out.FreeDrivers = append(out.FreeDrivers, freeDriver(d, at[d.ID.String()]))
	}
	for i, a := range alerts {
		out.Alerts[i] = alertJSON(a)
	}
	for i, a := range activity {
		out.Activity[i] = api.ActivityItem{Event: shipmentshttp.TimelineItem(eventOf(a), names), Shipment: api.ShipmentRef{Id: a.ShipmentID, TrackingNumber: a.TrackingNumber}}
	}
	if out.Figures.Drivers == 0 || vehicles == 0 || len(counts) == 0 {
		out.Setup = &api.OverviewSetup{Vehicle: vehicles > 0, Driver: out.Figures.Drivers > 0, Shipment: len(counts) > 0, DriverAppUrl: s.cfg.PublicURL + "/driver"}
	}
	if out.Board, err = s.overviewBoard(r, tab, in, pins, service.StandingOf(p, now).ReadOnly(), now); err != nil {
		return nil, err
	}
	return out, nil
}

// overviewBoard is the overview's shipments under one tab; in counts the
// company's shipments in some statuses.
func (s *Server) overviewBoard(r *http.Request, tab string, in func([]string) int, pins []service.DriverPin, readOnly bool, now time.Time) (api.OverviewBoard, error) {
	b := domain.BoardOf(tab)
	found, total, err := s.board.List(r.Context(), principal(r).TenantID, shipmentsapp.Filter{Statuses: b.Statuses, Sort: b.Sort}, 1, overviewRows)
	out := api.OverviewBoard{Tab: tab, ListTab: b.Tab, Total: total, Tabs: make([]api.BoardTab, len(domain.Boards))}
	if err != nil {
		return out, err
	}
	for i, code := range domain.Boards {
		l := officeCode(text.KindBoard, code)
		out.Tabs[i] = api.BoardTab{Code: l.Code, Label: l.Label}
		if code != "delivered" {
			n := in(domain.BoardOf(code).Statuses)
			out.Tabs[i].Count = &n
		}
	}
	seen := make(map[uuid.UUID]fleetroot.Position, len(pins))
	for _, pin := range pins {
		seen[uuidOf(pin.ID)] = fleetroot.Position{Lat: pin.Lat, Lng: pin.Lng, At: pin.At}
	}
	out.Shipments = shipmentshttp.BoardView{Site: s.cfg.PublicURL, ReadOnly: readOnly, Now: now, Seen: seen}.Loads(found)
	return out, nil
}

func freeDriver(d fleet.ListedDriver, pin *service.DriverPin) api.FreeDriver {
	out := api.FreeDriver{Id: d.ID, Name: d.Name, Phone: d.Phone, Connection: connection(d.LastSyncAt())}
	if v := d.Vehicle; v != nil {
		out.Vehicle = vehicleRef(v.ID, v.Plate)
	}
	if pin != nil {
		town, m := geo.Nearest(pin.Lat, pin.Lng)
		km := m / 1000
		out.Near, out.NearKm, out.SeenAt = &town.Name, &km, utcSet(pin.At)
	}
	return out
}

func alertJSON(a db.ListAlertsRow) api.Alert {
	out := api.Alert{
		Id: a.ID, Type: officeCode(text.KindAlert, a.AlertType), Severity: officeCode(text.KindSeverity, a.Severity), Message: a.Message, At: a.CreatedAt.UTC(),
		Vehicle: vehicleRef(database.OrZero(a.VehicleID), deref(a.VehiclePlate)), Actions: []string{},
	}
	if a.ShipmentID != nil {
		out.Shipment = &api.AlertShipment{Id: *a.ShipmentID, TrackingNumber: deref(a.TrackingNumber), Destination: a.DestinationCity}
	}
	if a.DriverID != nil {
		out.Driver = &api.AlertDriver{Id: *a.DriverID, Name: deref(a.DriverName), Phone: a.DriverPhone}
	}
	if a.CustomerPhone != nil && service.AboutCustomer(a.AlertType) {
		out.Customer = &api.Party{Name: deref(a.CustomerName), Phone: *a.CustomerPhone}
	}
	if a.AcknowledgedAt != nil {
		out.Resolved = &api.AlertResolution{At: a.AcknowledgedAt.UTC(), By: a.ResolvedByName, Note: deref(a.ResolutionNote)}
	} else {
		out.Actions = append(out.Actions, "resolve")
	}
	return out
}

func (s *Server) apiFleetMap(w http.ResponseWriter, r *http.Request) {
	tenant, err := s.svc.Tenants.Get(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	m, err := s.svc.Tracking.Map(r.Context(), tenant.ID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	meta, now := fleetMapMeta(tenant.RegionCity), time.Now()
	out := api.FleetMap{
		Drivers: make([]api.MapDriver, len(m.Drivers)), Shipments: make([]api.MapShipment, len(m.Shipments)),
		Center: api.MapCenter{Lat: meta.Center.Lat, Lng: meta.Center.Lng, Zoom: meta.Center.Zoom}, Regions: make([]api.MapRegion, len(meta.Regions)),
	}
	for i, d := range m.Drivers {
		pin := api.MapDriver{
			Id: uuidOf(d.ID), Name: d.Name, Lat: d.Lat, Lng: d.Lng, At: d.At.UTC(), SpeedKph: d.SpeedKPH, Battery: intOf(d.Battery),
			Connection: officeCode(text.KindConnection, d.State), Paused: d.Paused, PowerSaving: d.PowerSaving, Region: d.Region,
		}
		if d.Phone != "" {
			pin.Phone = &d.Phone
		}
		if d.LastSync != nil {
			pin.LastSyncAt = utcSet(*d.LastSync)
		}
		out.Drivers[i] = pin
	}
	for i, sh := range m.Shipments {
		pin := api.MapShipment{
			Id: uuidOf(sh.ID), TrackingNumber: sh.TrackingNumber, Status: officeCode(text.KindStatus, sh.Status), Priority: officeCode(text.KindPriority, sh.Priority),
			Customer: sh.Customer, Origin: mapPlace(sh.Origin, sh.OriginLat, sh.OriginLng), Destination: mapPlace(sh.Destination, sh.Lat, sh.Lng),
			Late: sh.ETA != nil && now.After(*sh.ETA), Progress: sh.Progress, Regions: sh.Regions,
		}
		if sh.ETA != nil {
			pin.Due = utcSet(*sh.ETA)
		}
		if sh.DriverID != "" {
			id := uuidOf(sh.DriverID)
			pin.DriverId, pin.DriverName = &id, &sh.DriverName
		}
		out.Shipments[i] = pin
	}
	for i, reg := range meta.Regions {
		out.Regions[i] = api.MapRegion{Name: reg.Name, Bounds: [][]float64{reg.Bounds[0][:], reg.Bounds[1][:]}}
	}
	writeJSON(w, http.StatusOK, out)
}

// uuidOf is an ID the services wrote as text.
func uuidOf(s string) types.UUID {
	id, _ := parseID(s)
	return id
}

func mapPlace(town string, lat, lng *float64) api.MapPlace {
	out := api.MapPlace{Lat: lat, Lng: lng}
	if town != "" {
		out.Town = &town
	}
	return out
}

// mapMeta frames the fleet map: where it opens when there is nothing on it
// (AC-028.8), and the regions its filter offers (AC-028.5).
type mapMeta struct {
	Center  mapCenter   `json:"center"`
	Regions []mapRegion `json:"regions"`
}

type mapCenter struct {
	Lat  float64 `json:"lat"`
	Lng  float64 `json:"lng"`
	Zoom int     `json:"zoom"`
}

type mapRegion struct {
	Name string `json:"name"`
	// Bounds are the south-west and north-east corners.
	Bounds [2][2]float64 `json:"bounds"`
}

// fleetMapMeta centres the map on the company's home town, or on the whole
// country when the town is unknown.
func fleetMapMeta(homeTown string) mapMeta {
	m := mapMeta{Center: mapCenter{Lat: 9.0, Lng: 39.5, Zoom: 6}}
	if p, ok := geo.Lookup(homeTown); ok {
		m.Center = mapCenter{Lat: p.Lat, Lng: p.Lng, Zoom: 8}
	}
	for _, r := range geo.Regions() {
		m.Regions = append(m.Regions, mapRegion{Name: r.Name, Bounds: [2][2]float64{{r.South, r.West}, {r.North, r.East}}})
	}
	return m
}

// eventOf is an entry of the company's activity as its load's history has it.
func eventOf(a shipments.ActivityEntry) shipments.Event {
	return shipments.Event{
		ID: a.ID, ShipmentID: a.ShipmentID, EventType: a.EventType, FromStatus: a.FromStatus, ToStatus: a.ToStatus,
		DriverID: a.DriverID, PreviousDriverID: a.PreviousDriverID, ActorName: a.ActorName, Source: a.Source,
		Note: a.Note, Reason: a.Reason, Details: a.Details, OccurredAt: a.OccurredAt, CreatedAt: a.CreatedAt,
	}
}
