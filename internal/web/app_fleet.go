package web

import (
	"net/http"
	"sort"
	"strings"

	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/service"
)

// urgent is whether papers want attention.
func (p paperView) urgent() bool {
	return p.State == service.PaperDue || p.State == service.PaperLapsed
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
