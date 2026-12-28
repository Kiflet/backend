package web

import (
	"strings"
	"time"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/geo"
)

type driverRow struct {
	db.ListDriversWithStatusRow
	Group   fleet.DriverGroup
	Near    string
	Licence fleet.PaperState
}

func (s *Server) driverRows(rows []db.ListDriversWithStatusRow) []driverRow {
	out := make([]driverRow, len(rows))
	for i, d := range rows {
		r := driverRow{ListDriversWithStatusRow: d, Group: fleet.GroupDriver(d.IsActive, d.ActiveShipments, d.OnDuty), Licence: s.licenceState(d.LicenceExpiresOn)}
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
