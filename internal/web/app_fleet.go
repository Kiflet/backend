package web

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
)

// paperView is a licence, insurance or inspection date as the lists show
// it: the month while it is far off, the day once it is close.
type paperView struct {
	State string // service.PaperValid, PaperDue, PaperLapsed, or empty
	Text  string
	Date  pgtype.Date
}

func (s *Server) paper(d pgtype.Date) paperView {
	st := service.PaperState(d, time.Now().In(s.cfg.Timezone))
	switch st {
	case service.PaperNone:
		return paperView{}
	case service.PaperValid:
		return paperView{State: st, Text: d.Time.Format("Jan 2006"), Date: d}
	}
	return paperView{State: st, Text: d.Time.Format("2 Jan 2006"), Date: d}
}

// urgent is whether papers want attention.
func (p paperView) urgent() bool {
	return p.State == service.PaperDue || p.State == service.PaperLapsed
}

type driverRow struct {
	db.ListDriversWithStatusRow
	Group   string
	Near    string
	Licence paperView
}

func (s *Server) driverRows(rows []db.ListDriversWithStatusRow) []driverRow {
	out := make([]driverRow, len(rows))
	for i, d := range rows {
		r := driverRow{ListDriversWithStatusRow: d, Group: fleet.DriverGroup(d.IsActive, d.ActiveShipments, d.OnDuty), Licence: s.paper(d.LicenceExpiresOn)}
		if town, inside, ok := lastTown(d); ok {
			r.Near = town
			if !inside {
				r.Near = "Near " + town
			}
		}
		out[i] = r
	}
	return out
}

// lastTown is the town a driver was last in, or near, when that was within
// the week.
func lastTown(d db.ListDriversWithStatusRow) (town string, inside, ok bool) {
	if !d.PositionAt.Valid || time.Since(d.PositionAt.Time) >= 7*24*time.Hour {
		return "", false, false
	}
	place, m := geo.Nearest(d.PositionLat, d.PositionLng)
	return place.Name, m < 2000, true
}

func (s *Server) driverList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	q := r.URL.Query()
	tab := q.Get("tab")
	if q.Get("inactive") != "" {
		tab = fleet.DriverInactive
	}
	all, err := s.svc.Users.Drivers(r.Context(), p.TenantID, false, strings.TrimSpace(q.Get("q")))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	usage, err := s.svc.Tenants.Usage(r.Context(), p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := s.driverRows(all)
	counts := map[string]int{}
	var shown, due []driverRow
	for _, d := range rows {
		counts[d.Group]++
		if d.Group != fleet.DriverInactive {
			counts["all"]++
			if d.Licence.urgent() {
				due = append(due, d)
			}
		}
		if (tab == "" && d.Group != fleet.DriverInactive) || d.Group == tab {
			shown = append(shown, d)
		}
	}
	sort.SliceStable(due, func(i, j int) bool { return due[i].LicenceExpiresOn.Time.Before(due[j].LicenceExpiresOn.Time) })
	v := s.view(w, r, "Drivers", "drivers", map[string]any{
		"Drivers": shown, "Tab": tab, "Counts": counts, "Usage": usage, "Due": due,
		"Search": strings.TrimSpace(q.Get("q")),
	})
	s.render(w, r, http.StatusOK, "app/drivers", v)
}

// driverRemind texts a driver to renew their licence.
func (s *Server) driverRemind(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	back := "/app/drivers"
	if strings.HasPrefix(r.PostFormValue("back"), "/app/drivers/") {
		back = r.PostFormValue("back")
	}
	err = s.svc.Users.RemindLicence(r.Context(), principal(r), id, clientInfo(r))
	s.actionResult(w, r, back, err, "Reminder sent by SMS.")
}

type vehicleRow struct {
	db.ListVehiclesWithDriversRow
	Group      string
	Insurance  paperView
	Inspection paperView
}

// vehiclePaper is one of a vehicle's papers that wants attention.
type vehiclePaper struct {
	Row vehicleRow
	// Kind is the paper: insurance or inspection. What is its words.
	Kind, What string
	Paper      paperView
}

// vehicleList is a company's vehicles as its page lists them.
type vehicleList struct {
	shown    []vehicleRow
	due      []vehiclePaper // the first to run out first
	counts   map[string]int // by group, with "all" and "papers"
	capacity float64        // of those in service, in kg
}

// vehicleRows puts vehicles into their groups, and narrows those shown to a
// tab (a group, "papers" for papers due, or "" or "all") and a search.
func (s *Server) vehicleRows(all []db.ListVehiclesWithDriversRow, tab, search string) vehicleList {
	out := vehicleList{counts: map[string]int{}}
	search = strings.ToLower(strings.TrimSpace(search))
	for _, vh := range all {
		row := vehicleRow{ListVehiclesWithDriversRow: vh, Group: fleet.VehicleGroup(vh.IsActive, vh.OnRoad, vh.ActiveShipments),
			Insurance: s.paper(vh.InsuranceExpiresOn), Inspection: s.paper(vh.InspectionDueOn)}
		out.counts[row.Group]++
		out.counts["all"]++
		papersDue := false
		if vh.IsActive {
			out.capacity += toFloat(vh.CapacityKg)
			for _, pp := range []vehiclePaper{{row, "insurance", "Insurance", row.Insurance}, {row, "inspection", "Annual inspection (ቦሎ)", row.Inspection}} {
				if pp.Paper.urgent() {
					out.due, papersDue = append(out.due, pp), true
				}
			}
			if papersDue {
				out.counts["papers"]++
			}
		}
		if search != "" && !strings.Contains(strings.ToLower(vh.PlateNumber+" "+vh.DriverNames), search) {
			continue
		}
		if tab == "" || tab == "all" || tab == row.Group || tab == "papers" && papersDue {
			out.shown = append(out.shown, row)
		}
	}
	sort.SliceStable(out.due, func(i, j int) bool { return out.due[i].Paper.Date.Time.Before(out.due[j].Paper.Date.Time) })
	return out
}

func (s *Server) vehicleList(w http.ResponseWriter, r *http.Request) {
	all, err := s.svc.Vehicles.List(r.Context(), principal(r).TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tab, search := r.URL.Query().Get("tab"), strings.TrimSpace(r.URL.Query().Get("q"))
	list := s.vehicleRows(all, tab, search)
	s.render(w, r, http.StatusOK, "app/vehicles", s.view(w, r, "Vehicles", "vehicles", map[string]any{
		"Vehicles": list.shown, "Tab": tab, "Counts": list.counts, "Due": list.due, "CapacityKg": list.capacity, "Search": search,
	}))
}
