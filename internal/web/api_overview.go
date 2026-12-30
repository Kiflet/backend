package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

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
		r.Get("/map/fleet", asStaff(s.ops.GetFleetMap))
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
	seen, err := s.whereabouts.LastPositions(ctx, tenant.ID)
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
	for _, d := range free[:min(len(free), overviewFree)] {
		out.FreeDrivers = append(out.FreeDrivers, freeDriver(d, seen))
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
	if out.Board, err = s.overviewBoard(r, tab, in, seen, service.StandingOf(p, now).ReadOnly(), now); err != nil {
		return nil, err
	}
	return out, nil
}

// overviewBoard is the overview's shipments under one tab; in counts the
// company's shipments in some statuses.
func (s *Server) overviewBoard(r *http.Request, tab string, in func([]string) int, seen map[uuid.UUID]fleetroot.Position, readOnly bool, now time.Time) (api.OverviewBoard, error) {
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
	out.Shipments = shipmentshttp.BoardView{Site: s.cfg.PublicURL, ReadOnly: readOnly, Now: now, Seen: seen}.Loads(found)
	return out, nil
}

func freeDriver(d fleet.ListedDriver, seen map[uuid.UUID]fleetroot.Position) api.FreeDriver {
	out := api.FreeDriver{Id: d.ID, Name: d.Name, Phone: d.Phone, Connection: connection(d.LastSyncAt())}
	if v := d.Vehicle; v != nil {
		out.Vehicle = vehicleRef(v.ID, v.Plate)
	}
	if at, ok := seen[d.ID]; ok {
		town, m := geo.Nearest(at.Lat, at.Lng)
		km := m / 1000
		out.Near, out.NearKm, out.SeenAt = &town.Name, &km, utcSet(at.At)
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

// eventOf is an entry of the company's activity as its load's history has it.
func eventOf(a shipments.ActivityEntry) shipments.Event {
	return shipments.Event{
		ID: a.ID, ShipmentID: a.ShipmentID, EventType: a.EventType, FromStatus: a.FromStatus, ToStatus: a.ToStatus,
		DriverID: a.DriverID, PreviousDriverID: a.PreviousDriverID, ActorName: a.ActorName, Source: a.Source,
		Note: a.Note, Reason: a.Reason, Details: a.Details, OccurredAt: a.OccurredAt, CreatedAt: a.CreatedAt,
	}
}
