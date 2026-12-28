package web

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	ctx := r.Context()
	counts, err := s.svc.Shipments.StatusCounts(ctx, p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := time.Now().In(s.cfg.Timezone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.cfg.Timezone)
	deliveredToday, err := s.svc.Shipments.DeliveredSince(ctx, p.TenantID, today)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	alerts, openAlerts, err := s.svc.Alerts.List(ctx, p.TenantID, service.AlertFilter{OpenOnly: true, PerPage: 4})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	activity, err := s.svc.Shipments.Activity(ctx, p.TenantID, 20)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	drivers, err := s.svc.Users.Drivers(ctx, p.TenantID, false, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	names := make(map[pgtype.UUID]string, len(drivers))
	var onDuty, activeDrivers int
	for _, d := range drivers {
		names[d.ID] = d.FullName
		if d.IsActive {
			activeDrivers++
		}
		if d.OnDuty {
			onDuty++
		}
	}
	items := make([]timelineItem, 0, len(activity))
	for _, a := range activity {
		it := timelineFrom(activityEvent(a), names)
		it.TrackingNumber = a.TrackingNumber
		it.ShipmentID = a.ShipmentID.String()
		items = append(items, it)
	}
	mapData, err := s.svc.Tracking.Map(ctx, p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	usage, err := s.svc.Tenants.Usage(ctx, p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tenant, err := s.svc.Tenants.Get(ctx, p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	board := dashboardBoards[0]
	for _, b := range dashboardBoards {
		if b.Key == r.URL.Query().Get("board") {
			board = b
		}
	}
	rows, boardTotal, err := s.svc.Shipments.List(ctx, p.TenantID, service.ShipmentFilter{Statuses: board.Statuses, Sort: board.Sort, PerPage: 8})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	onRoad := make([]boardRow, 0, len(rows))
	progress := progressFrom(mapData.Drivers, rows)
	for _, row := range rows {
		onRoad = append(onRoad, boardRow{ListShipmentsRow: row, Progress: progress[row.Shipment.ID.String()]})
	}

	active := int64(0)
	for _, st := range model.ActiveStatuses {
		active += counts[st]
	}
	v := s.view(w, r, "Overview", "dashboard", map[string]any{
		"Counts":         counts,
		"Active":         active,
		"Attention":      counts[model.StatusDelayed] + counts[model.StatusIssue],
		"DeliveredToday": deliveredToday,
		"Alerts":         alerts,
		"OpenAlerts":     openAlerts,
		"Activity":       items,
		"Board":          board,
		"Boards":         dashboardBoards,
		"OnRoad":         onRoad,
		"BoardTotal":     boardTotal,
		"BoardCounts":    boardCounts(counts),
		"Map":            mapData,
		"MapMeta":        fleetMapMeta(tenant.RegionCity),
		"Drivers":        drivers,
		"OnDuty":         onDuty,
		"ActiveDrivers":  activeDrivers,
		"Usage":          usage,
		"GettingStarted": usage.ActiveDrivers == 0 || usage.Vehicles == 0 || len(counts) == 0,
	})
	s.render(w, r, http.StatusOK, "app/dashboard", v)
}

// boardRow is a shipment in the overview's table, with how far along it is.
type boardRow struct {
	db.ListShipmentsRow
	Progress *int
}

// dashboardBoard is a tab of the overview's table of shipments.
type dashboardBoard struct {
	Key, Label string
	Statuses   []string
	Sort       string
	// Tab is the same list on the Shipments page.
	Tab string
}

var dashboardBoards = func() []dashboardBoard {
	out := make([]dashboardBoard, len(domain.Boards))
	for i, code := range domain.Boards {
		b := domain.BoardOf(code)
		out[i] = dashboardBoard{Key: code, Label: text.Label(text.English, text.Office, text.KindBoard, code), Statuses: b.Statuses, Sort: b.Sort, Tab: b.Tab}
	}
	return out
}()

// boardCounts counts the shipments under each tab of the overview's table;
// delivered ones are many and old, so that tab has no count.
func boardCounts(counts map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for _, b := range dashboardBoards {
		if b.Key == "delivered" {
			continue
		}
		for _, st := range b.Statuses {
			out[b.Key] += counts[st]
		}
	}
	return out
}

func (s *Server) apiMap(w http.ResponseWriter, r *http.Request) {
	m, err := s.svc.Tracking.Map(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) apiBadge(w http.ResponseWriter, r *http.Request) {
	n, err := s.svc.Alerts.Unread(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"unread": n})
}

// ---------------------------------------------------------------------------
// Timeline
// ---------------------------------------------------------------------------
