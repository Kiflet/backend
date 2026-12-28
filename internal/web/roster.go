package web

import (
	"sort"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
)

// paperView is a licence, insurance or inspection date as the lists show
// it: the month while it is far off, the day once it is close.
type paperView struct {
	State string // service.PaperValid, PaperDue, PaperLapsed, or empty
	Text  string
	Date  *time.Time
}

// urgent is whether papers want attention.
func (p paperView) urgent() bool {
	return p.State == service.PaperDue || p.State == service.PaperLapsed
}

func (s *Server) paper(d *time.Time) paperView {
	st := service.PaperState(d, time.Now().In(s.cfg.Timezone))
	switch st {
	case service.PaperNone:
		return paperView{}
	case service.PaperValid:
		return paperView{State: st, Text: database.OrZero(d).Format("Jan 2006"), Date: d}
	}
	return paperView{State: st, Text: database.OrZero(d).Format("2 Jan 2006"), Date: d}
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
	if d.PositionAt == nil || time.Since(*d.PositionAt) >= 7*24*time.Hour {
		return "", false, false
	}
	place, m := geo.Nearest(d.PositionLat, d.PositionLng)
	return place.Name, m < 2000, true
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
	sort.SliceStable(out.due, func(i, j int) bool {
		return database.OrZero(out.due[i].Paper.Date).Before(database.OrZero(out.due[j].Paper.Date))
	})
	return out
}

// groupStaff puts the staff a search finds in the team page's three groups.
func groupStaff(staff []db.User, search string) (members, waiting, former []db.User) {
	search = strings.ToLower(strings.TrimSpace(search))
	for _, u := range staff {
		if u.Role == model.RoleDriver {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(u.FullName+" "+deref(u.Email)+" "+deref(u.Phone)), search) {
			continue
		}
		switch {
		case !u.IsActive || u.AnonymisedAt != nil:
			former = append(former, u)
		case u.PasswordResetRequired && u.LastLoginAt == nil:
			waiting = append(waiting, u)
		default:
			members = append(members, u)
		}
	}
	return members, waiting, former
}

// formDay is a date as a date input holds it.
func formDay(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format("2006-01-02")
}
