package web

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/service"
)

// tabCounts are how many shipments each tab holds, from those in each
// status.
func tabCounts(statuses map[string]int64) map[string]int {
	out := map[string]int{}
	for _, n := range statuses {
		out["all"] += int(n)
	}
	for _, code := range domain.Tabs {
		for _, st := range domain.TabStatuses(code) {
			out[code] += int(statuses[st])
		}
	}
	return out
}

func (s *Server) parseDate(v string, endOfDay bool) *time.Time {
	t, err := time.ParseInLocation("2006-01-02", v, s.cfg.Timezone)
	if err != nil {
		return nil
	}
	if endOfDay {
		t = t.AddDate(0, 0, 1)
	}
	return &t
}

func (s *Server) shipmentFilter(q url.Values) service.ShipmentFilter {
	f := service.ShipmentFilter{
		Statuses:    q["status"],
		DriverID:    q.Get("driver"),
		VehicleID:   q.Get("vehicle"),
		Priority:    q.Get("priority"),
		From:        s.parseDate(q.Get("from"), false),
		To:          s.parseDate(q.Get("to"), true),
		Origin:      q.Get("origin"),
		Destination: q.Get("destination"),
		Query:       q.Get("q"),
		Sort:        q.Get("sort"),
	}
	f.Page, _ = strconv.Atoi(q.Get("page"))
	f.PerPage = 25
	if len(f.Statuses) == 0 {
		f.Statuses = domain.TabStatuses(q.Get("tab"))
	}
	return f
}

// listParams are the query parameters that make up a view of the shipment
// list: what a saved view keeps.
var listParams = []string{"tab", "q", "status", "driver", "vehicle", "priority", "origin", "destination", "from", "to", "sort"}

// viewQuery reduces a query string to the list's own parameters, without
// empty ones, the page or the export format.
func viewQuery(q url.Values) string {
	out := url.Values{}
	for _, k := range listParams {
		for _, v := range q[k] {
			if v = strings.TrimSpace(v); v != "" {
				out.Add(k, v)
			}
		}
	}
	return out.Encode()
}
