package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// shipmentTab is a tab above the shipment list; the first, for all of
// them, has no key.
type shipmentTab struct {
	Key, Label string
	Statuses   []string
}

var shipmentTabs = func() []shipmentTab {
	out := make([]shipmentTab, len(domain.Tabs))
	for i, code := range domain.Tabs {
		out[i] = shipmentTab{Key: code, Label: text.Label(text.English, text.Office, text.KindShipmentTab, code), Statuses: domain.TabStatuses(code)}
	}
	out[0].Key = ""
	return out
}()

// sortColumn is a sortable header of the shipment list (FR-029 AC-029.2).
type sortColumn struct {
	Key, Label string
	// Href sorts by the column, or reverses the order when it is already
	// sorted by it.
	Href string
	// Dir is "ascending" or "descending" for the column sorted by.
	Dir string
	Num bool
}

func sortColumns(q url.Values) []sortColumn {
	cols := []struct {
		key, label, asc, desc string
		num                   bool
	}{
		{"shipment", "Shipment", "tracking", "tracking_desc", false},
		{"route", "Route", "route", "route_desc", false},
		{"customer", "Customer", "customer", "customer_desc", false},
		{"driver", "Driver", "driver", "driver_desc", false},
		{"status", "Status", "status", "status_desc", false},
		{"progress", "Progress", "", "", false},
		{"due", "Due", "eta_asc", "eta_desc", true},
	}
	cur := q.Get("sort")
	out := make([]sortColumn, 0, len(cols))
	for _, c := range cols {
		sc := sortColumn{Key: c.key, Label: c.label, Num: c.num}
		if c.asc == "" {
			out = append(out, sc) // not sortable: no link
			continue
		}
		next := c.asc
		switch cur {
		case c.asc:
			sc.Dir, next = "ascending", c.desc
		case c.desc:
			sc.Dir = "descending"
		}
		v := url.Values{}
		for k, vs := range q {
			if k != "page" && k != "sort" && k != "highlight" {
				v[k] = vs
			}
		}
		v.Set("sort", next)
		sc.Href = "/app/shipments?" + v.Encode()
		out = append(out, sc)
	}
	return out
}

// searchTerm is what the list highlights for a search: a phone number
// typed in any form as it is stored.
func searchTerm(q string) string {
	q = strings.TrimSpace(q)
	if local, err := phone.Normalize(q); err == nil {
		return local
	}
	return q
}

// savedView is a saved filter as the list shows it.
type savedView struct {
	ID, Name, Href string
	Current        bool
}

func (s *Server) shipmentList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	q := r.URL.Query()
	f := s.shipmentFilter(q)
	if q.Get("format") == "csv" {
		s.shipmentCSV(w, r, f)
		return
	}
	rows, total, err := s.svc.Shipments.List(r.Context(), p.TenantID, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	drivers, err := s.svc.Users.Drivers(r.Context(), p.TenantID, false, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.svc.Shipments.SavedFilters(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	current := viewQuery(q)
	views := make([]savedView, 0, len(saved))
	for _, sv := range saved {
		views = append(views, savedView{ID: sv.ID.String(), Name: sv.Name, Href: "/app/shipments?" + sv.Query, Current: sv.Query == current})
	}
	// Pending rows can be ticked and assigned together (FR-007 AC-007.1).
	var pending bool
	for _, row := range rows {
		pending = pending || row.Shipment.Status == model.StatusPending
	}
	var vehicles []db.Vehicle
	var maxActive int32
	if pending {
		if vehicles, err = s.svc.Vehicles.Active(r.Context(), p.TenantID); err != nil {
			s.fail(w, r, err)
			return
		}
		tenant, err := s.svc.Tenants.Get(r.Context(), p.TenantID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		maxActive = tenant.MaxActivePerDriver
	}
	counts, err := s.svc.Shipments.StatusCounts(r.Context(), p.TenantID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	progress, err := s.progress(r.Context(), p.TenantID, rows)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page := max(f.Page, 1)
	pages := int((total + int64(f.PerPage) - 1) / int64(f.PerPage))
	filtered := q.Get("q") != "" || q.Get("driver") != "" || q.Get("priority") != "" || q.Get("from") != "" ||
		q.Get("to") != "" || q.Get("origin") != "" || q.Get("destination") != "" || len(q["status"]) > 0
	v := s.view(w, r, "Shipments", "shipments", map[string]any{
		"Rows": rows, "Total": total, "Page": page, "Pages": pages, "Tabs": shipmentTabs, "Tab": q.Get("tab"),
		"Drivers": drivers, "Statuses": model.AllStatuses, "Priorities": model.Priorities, "Filtered": filtered,
		"Towns": geo.Places(), "Highlight": q.Get("highlight"), "Search": searchTerm(q.Get("q")),
		"Columns": sortColumns(q), "Views": views, "ViewQuery": current, "Pending": pending,
		"Vehicles": vehicles, "MaxActive": maxActive, "Back": r.URL.RequestURI(),
		"TabCounts": tabCounts(counts), "Progress": progress, "PerPage": f.PerPage,
	})
	s.render(w, r, http.StatusOK, "app/shipments", v)
}

// shipmentBulkAssign assigns the ticked shipments to one driver and says
// what became of each.
func (s *Server) shipmentBulkAssign(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	var ids []pgtype.UUID
	for _, raw := range r.PostForm["id"] {
		id, err := parseID(raw)
		if err != nil {
			continue
		}
		ids = append(ids, id)
	}
	res, err := s.svc.Shipments.AssignMany(r.Context(), actor(r), ids, r.PostFormValue("driver_id"), r.PostFormValue("vehicle_id"))
	if err != nil {
		s.actionResult(w, r, "/app/shipments?tab=pending", err, "")
		return
	}
	var done, failed []string
	for _, o := range res {
		if o.Err == nil {
			done = append(done, o.TrackingNumber)
		} else {
			name := o.TrackingNumber
			if name == "" {
				name = "One shipment" // not this company's, or gone
			}
			failed = append(failed, name+": "+truncateText(o.Err.Message, 140))
		}
	}
	var msg string
	switch len(done) {
	case 0:
	case 1:
		msg = "Assigned " + done[0] + "."
	default:
		msg = fmt.Sprintf("Assigned %d shipments.", len(done))
	}
	if len(failed) > 0 {
		shown := failed
		if len(shown) > 3 {
			shown = shown[:3]
		}
		more := ""
		if len(failed) > len(shown) {
			more = fmt.Sprintf(" And %d more.", len(failed)-len(shown))
		}
		msg = strings.TrimSpace(msg + " Not assigned: " + strings.Join(shown, " · ") + more)
		s.back(w, r, "/app/shipments?tab=pending", "error", msg)
		return
	}
	s.back(w, r, "/app/shipments?tab=pending", "success", msg)
}

// shipmentViewSave saves the list's current filter under a name.
func (s *Server) shipmentViewSave(w http.ResponseWriter, r *http.Request) {
	query, _ := url.ParseQuery(r.PostFormValue("query"))
	vq := viewQuery(query)
	back := "/app/shipments"
	if vq != "" {
		back += "?" + vq
	}
	_, err := s.svc.Shipments.SaveFilter(r.Context(), principal(r), r.PostFormValue("name"), vq)
	s.actionResult(w, r, back, err, "View saved. It's above the list from now on.")
}

func (s *Server) shipmentViewDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.notFound(w, r)
		return
	}
	err = s.svc.Shipments.DeleteFilter(r.Context(), principal(r), id)
	s.actionResult(w, r, "/app/shipments", err, "View removed.")
}
