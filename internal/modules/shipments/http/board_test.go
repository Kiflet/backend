package http

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

var addis = time.FixedZone("EAT", 3*60*60)

// list is the list of loads, the views of it and tracking, played.
type list struct {
	loads    []app.Listed
	fails    map[string]error
	readOnly bool

	asked        app.Filter
	page, length int
	saved        [2]string
	removed      uuid.UUID
}

func (l *list) List(
	_ context.Context, tenantID uuid.UUID, f app.Filter, page, length int,
) ([]app.Listed, int, error) {
	l.asked, l.page, l.length = f, page, length
	if tenantID != company {
		return nil, 0, errors.New("another company's")
	}
	return l.loads, 7, l.fails["List"]
}

// Every gives the loads, and then what fails.
func (l *list) Every(_ context.Context, tenantID uuid.UUID, f app.Filter) iter.Seq2[app.Listed, error] {
	l.asked = f
	return func(yield func(app.Listed, error) bool) {
		for _, load := range l.loads {
			if tenantID != company || !yield(load, nil) {
				return
			}
		}
		if err := l.fails["Every"]; err != nil {
			yield(app.Listed{}, err)
		}
	}
}

func (l *list) Counts(context.Context, uuid.UUID) (map[string]int, error) {
	return map[string]int{domain.StatusPending: 2, domain.StatusDelayed: 1}, l.fails["Counts"]
}

func (l *list) DeliveredToday(context.Context, uuid.UUID) (int, error) {
	return 5, l.fails["DeliveredToday"]
}

func (l *list) Latest(_ context.Context, tenantID uuid.UUID, most int) ([]app.Latest, error) {
	if tenantID != company || most != 20 {
		return nil, errors.New("another company's, or not the last 20")
	}
	return []app.Latest{{
		Event: shipments.Event{
			EventType: "assigned", ActorName: "Almaz", Source: "web", DriverID: &driver, OccurredAt: morning, ShipmentID: truck,
			Latitude: new(8.59), Longitude: new(39.12),
		},
		TrackingNumber: "ET-20261229-AAAAAAAAAA",
	}}, l.fails["Latest"]
}

func (l *list) Names(context.Context, uuid.UUID) (fleet.Names, error) {
	return fleet.Names{
		Drivers:  []fleet.DriverName{{ID: driver, Name: "Abebe", Active: true}, {Name: "Bekele"}},
		Vehicles: []fleet.VehicleName{{ID: truck, Plate: "3-A1 AA"}},
	}, l.fails["Names"]
}

func (l *list) LastPositions(context.Context, uuid.UUID) (map[uuid.UUID]fleet.Position, error) {
	return map[uuid.UUID]fleet.Position{driver: {Lat: 8.785, Lng: 39.005}}, l.fails["LastPositions"]
}

// saved are the views.
type saved struct{ *list }

func (s saved) List(_ context.Context, by identity.Actor) ([]app.View, error) {
	if by.TenantID != company || by.UserID == uuid.Nil {
		return nil, errors.New("no one's")
	}
	return []app.View{{ID: truck, Name: "Late", Query: "tab=attention"}}, s.fails["Views"]
}

func (s saved) Save(_ context.Context, _ identity.Actor, name, query string) (app.View, error) {
	s.saved = [2]string{name, query}
	return app.View{ID: truck, Name: name, Query: query}, s.fails["Views"]
}

func (s saved) Remove(_ context.Context, _ identity.Actor, id uuid.UUID) error {
	s.removed = id
	return s.fails["Views"]
}

func (l *list) call(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, New(Deps{
		Board: l, Views: saved{l}, Positions: l, Site: "https://kiflet.example",
		ReadOnly: func(p *identity.Principal) bool { return l.readOnly && p.TenantID == company },
		Now:      func() time.Time { return morning }, Zone: addis,
	}), method, path, body, nil)
}

// late is a load on the road, with all that a list shows of one.
func late() app.Listed {
	return app.Listed{
		Shipment: shipments.Shipment{
			ID: uuid.New(), TenantID: company, TrackingNumber: "ET-20261229-AAAAAAAAAA",
			Status: domain.StatusDelayed, StatusReason: new("weather"), Priority: domain.PriorityHigh,
			OriginCity: new("Addis Ababa"), OriginAddress: "=Kality", OriginLat: new(9.03), OriginLng: new(38.74),
			DestinationCity: new("Adama"), DestinationAddress: "Industrial zone", DestinationLat: new(8.54), DestinationLng: new(39.27),
			CustomerName: "Hana", CustomerPhone: "0911223344", ConsigneeName: new("Lakeside"), ConsigneePhone: new("0913220011"),
			CargoDescription: new("Cement"), CargoWeight: new(4000.0), CargoValue: new(1250.5), CargoPieces: new(int32(80)), CargoUnit: new("bags"),
			DriverID: &driver, VehicleID: &truck,
			CreatedAt: morning.Add(-24 * time.Hour), PickedUpAt: new(morning.Add(-3 * time.Hour)), EstimatedDelivery: new(morning.Add(-time.Hour)),
		},
		Driver: "Abebe", Plate: "3-A1 AA", DriverSyncedAt: new(morning.Add(-time.Hour)),
	}
}

func TestGetShipmentBoard(t *testing.T) {
	bare := app.Listed{Shipment: shipments.Shipment{ID: uuid.New(), Status: domain.StatusPending, Priority: domain.PriorityNormal, CreatedAt: morning.In(addis)}}
	l := &list{loads: []app.Listed{late(), bare}}
	var got api.ShipmentBoard
	read(t, l.call(t, http.MethodGet, "/shipments/board?page=2&per_page=10", ""), http.StatusOK, &got)
	if got.Total != 7 || got.Page != 2 || got.PerPage != 10 || l.page != 2 || l.length != 10 || len(got.Shipments) != 2 ||
		!slices.Equal(got.Actions, []string{"book", "import", "assign"}) {
		t.Errorf("the page: %+v", got)
	}
	if tabs := got.Tabs; len(tabs) != 6 || tabs[0].Code != "all" || tabs[0].Count != 3 || tabs[1].Count != 2 || tabs[3].Count != 1 {
		t.Errorf("tabs: %+v", tabs)
	}
	due, synced := morning.Add(-time.Hour), morning.Add(-time.Hour)
	want := api.BoardShipment{
		Id: l.loads[0].ID, TrackingNumber: "ET-20261229-AAAAAAAAAA", TrackingUrl: "https://kiflet.example/track/ET-20261229-AAAAAAAAAA",
		Status: api.CodeLabel{Code: "delayed", Label: "Delayed"}, StatusReason: got.Shipments[0].StatusReason, Priority: api.CodeLabel{Code: "high", Label: "High"},
		Origin: api.BoardPlace{Town: new("Addis Ababa"), Address: "=Kality"}, Destination: api.BoardPlace{Town: new("Adama"), Address: "Industrial zone"},
		Customer: api.Party{Name: "Hana", Phone: "0911223344"}, Receiver: &api.Party{Name: "Lakeside", Phone: "0913220011"},
		Cargo:   api.BoardCargo{Description: "Cement", WeightKg: 4000, Pieces: 80, Unit: "bags"},
		Vehicle: &api.VehicleRef{Id: truck, Plate: "3-A1 AA"},
		Driver: &api.BoardDriver{
			Id: driver, Name: "Abebe", Connection: api.CodeLabel{Code: "stale", Label: got.Shipments[0].Driver.Connection.Label}, LastSyncAt: &synced,
		},
		Progress: new(50), Due: &due, CreatedAt: morning.Add(-24 * time.Hour), Late: true, Actions: domain.Actions(domain.StatusDelayed),
	}
	if !reflect.DeepEqual(got.Shipments[0], want) {
		t.Errorf("a load on the road:\n%+v, want\n%+v", got.Shipments[0], want)
	}
	if r := got.Shipments[0].StatusReason; r == nil || r.Code != "weather" || r.Label == "" {
		t.Errorf("why it is late: %+v", r)
	}
	if b := got.Shipments[1]; b.Driver != nil || b.Vehicle != nil || b.Receiver != nil || b.StatusReason != nil || b.Progress != nil || b.Late ||
		b.Due != nil || b.DeliveredAt != nil || b.CreatedAt.Location() != time.UTC {
		t.Errorf("a load just booked: %+v", b)
	}

	// A company that hasn't paid starts no new work.
	l.readOnly = true
	read(t, l.call(t, http.MethodGet, "/shipments/board?page=x&per_page=x", ""), http.StatusOK, &got)
	if got.Page != 1 || got.PerPage != 50 || got.Actions == nil || len(got.Actions) != 0 || slices.Contains(got.Shipments[1].Actions, "assign") {
		t.Errorf("read-only: %+v", got)
	}
}

func TestFilterOf(t *testing.T) {
	day := func(d int) *time.Time { return new(time.Date(2026, 12, d, 0, 0, 0, 0, addis)) }
	for query, want := range map[string]app.Filter{
		"":                                 {},
		"?tab=&driver=&vehicle=&from=&to=": {},
		"?tab=pending":                     {Statuses: []string{"pending"}},
		"?tab=pending&status=issue&status=delayed":                  {Statuses: []string{"issue", "delayed"}},
		"?driver=" + driver.String() + "&vehicle=" + truck.String(): {DriverID: driver, VehicleID: truck},
		"?from=2026-12-01&to=2026-12-02":                            {From: day(1), Until: day(3)},
		"?q=cement&origin=Adama&destination=Mojo":                   {Search: "cement", Origin: "Adama", Destination: "Mojo"},
		"?priority=urgent&sort=eta_asc":                             {Priority: "urgent", Sort: "eta_asc"},
	} {
		for _, path := range []string{"/shipments/board", "/shipments.csv"} {
			l := &list{}
			w := l.call(t, http.MethodGet, path+query, "")
			if len(l.asked.Statuses) == 0 {
				l.asked.Statuses = nil
			}
			if w.Code != http.StatusOK || !reflect.DeepEqual(l.asked, want) {
				t.Errorf("%s%s: %d, asked for %+v, want %+v", path, query, w.Code, l.asked, want)
			}
		}
	}
	for query, message := range map[string]string{
		"tab=late":            `There is no tab \"late\".`,
		"status=flying":       `Unknown status \"flying\".`,
		"driver=me":           "Choose one of your drivers.",
		"vehicle=mine":        "Choose one of your vehicles.",
		"from=yesterday":      "Write the day as 2026-11-20.",
		"to=2026-13-01":       "Write the day as 2026-11-20.",
		"priority=low":        "Choose a priority.",
		"sort=weight":         `The list can't be sorted by \"weight\".`,
		"tab=late&driver=me":  "There is no tab",
		"driver=me&from=soon": "your drivers",
	} {
		field, _, _ := strings.Cut(query, "=")
		for _, path := range []string{"/shipments/board?", "/shipments.csv?"} {
			w := (&list{}).call(t, http.MethodGet, path+query, "")
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), message) || !strings.Contains(w.Body.String(), `"fields":{"`+field+`":`) {
				t.Errorf("%s%s: %d %s", path, query, w.Code, w.Body)
			}
		}
	}
}

func TestListShipments(t *testing.T) {
	l := &list{loads: []app.Listed{late()}}
	var got page
	w := l.call(t, http.MethodGet, "/shipments?page=3&per_page=20", "")
	read(t, w, http.StatusOK, &got)
	if got.Page != 3 || got.PerPage != 20 || got.Total != 7 || len(got.Data) != 1 || got.Data[0].ID != l.loads[0].ID {
		t.Errorf("answered %s", w.Body)
	}
	from, until := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC), time.Date(2026, 12, 2, 5, 0, 0, 0, time.UTC)
	w = l.call(t, http.MethodGet, "/shipments?status=pending,issue&driver_id="+driver.String()+"&priority=high&q=cement&sort=eta_asc"+
		"&created_from=2026-12-01T08:00:00%2B03:00&created_to=2026-12-02T05:00:00Z", "")
	if a := l.asked; w.Code != http.StatusOK || !slices.Equal(a.Statuses, []string{"pending", "issue"}) || a.DriverID != driver || a.Priority != "high" ||
		a.Search != "cement" || a.Sort != "eta_asc" || !a.From.Equal(from) || !a.Until.Equal(until) {
		t.Errorf("%d, asked for %+v", w.Code, l.asked)
	}
	// What is sent empty narrows nothing, and a page that isn't one is the first.
	w = l.call(t, http.MethodGet, "/shipments?status=&driver_id=&priority=&sort=&created_from=&page=x&per_page=1000", "")
	if !reflect.DeepEqual(l.asked, app.Filter{}) || w.Code != http.StatusOK || l.page != 1 || l.length != 50 {
		t.Errorf("%d, asked for %+v", w.Code, l.asked)
	}
	for query, message := range map[string]string{
		"status=pending,flying": `Unknown status \"flying\".`,
		"driver_id=me":          "Write driver_id as the ID of one of your drivers.",
		"priority=low":          "Choose a priority.",
		"sort=weight":           `The list can't be sorted by \"weight\".`,
		"created_from=today":    "Write created_from as 2026-11-20T08:00:00+03:00.",
		"created_to=2026-12-01": "Write created_to as 2026-11-20T08:00:00+03:00.",
	} {
		if w := l.call(t, http.MethodGet, "/shipments?"+query, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), message) {
			t.Errorf("%s: %d %s", query, w.Code, w.Body)
		}
	}
	l.loads = nil
	if w := l.call(t, http.MethodGet, "/shipments", ""); !strings.HasPrefix(w.Body.String(), `{"data":[],"page":1,"per_page":50,"total":7}`) {
		t.Errorf("none: %s", w.Body)
	}
}

func TestDownloadShipments(t *testing.T) {
	onTime, tooLate := late(), late()
	onTime.ActualDelivery, tooLate.ActualDelivery = onTime.EstimatedDelivery, new(morning)
	l := &list{loads: []app.Listed{late(), onTime, tooLate, {Shipment: shipments.Shipment{Status: domain.StatusPending, CreatedAt: morning}}}}
	w := l.call(t, http.MethodGet, "/shipments.csv", "")
	if h := w.Header(); w.Code != http.StatusOK || h.Get("Content-Type") != "text/csv; charset=utf-8" || h.Get("Cache-Control") != "" ||
		h.Get("Content-Disposition") != `attachment; filename="shipments-2026-12-30.csv"` {
		t.Errorf("answered %d, %v", w.Code, h)
	}
	lines := strings.Split(w.Body.String(), "\n")
	const start = "ET-20261229-AAAAAAAAAA,Delayed,high,2026-12-29 08:00,Hana,0911223344,Lakeside,0913220011,Addis Ababa,'=Kality,Adama,Industrial zone," +
		"Abebe,3-A1 AA,Cement,80 bags,4000,1250.5,2026-12-30 07:00,2026-12-30 05:00,"
	for i, want := range []string{
		"\ufeffTracking number,Status,Priority,Created,Customer,Customer phone,Receiver,Receiver phone,Origin,Origin address,Destination,Destination address," +
			"Driver,Vehicle,Cargo,Pieces,Weight (kg),Value (ETB),ETA,Picked up,Delivered,On time",
		start + ",", start + "2026-12-30 07:00,yes", start + "2026-12-30 08:00,no",
		",Pending,,2026-12-30 08:00,,,,,,,,,,,,,,,,,,", "",
	} {
		if i >= len(lines) || lines[i] != want {
			t.Fatalf("line %d of\n%s\nwant %s", i, w.Body, want)
		}
	}

	// One that fails on the way is cut off, and not saved for the whole.
	l.fails = map[string]error{"Every": errors.New("the database is down")}
	defer func() {
		if stopped, _ := recover().(error); !errors.Is(stopped, http.ErrAbortHandler) {
			t.Errorf("stopped with %v, want %v", stopped, http.ErrAbortHandler)
		}
	}()
	w = l.call(t, http.MethodGet, "/shipments.csv", "")
	t.Errorf("answered %d %s", w.Code, w.Body)
}

// gone is a browser that has stopped reading.
type gone struct {
	http.ResponseWriter
	takes int
}

func (g *gone) Write(p []byte) (int, error) {
	if g.takes--; g.takes < 0 {
		return 0, errors.New("the browser has gone")
	}
	return len(p), nil
}

func TestDownloadStopped(t *testing.T) {
	read := 0
	file := loadsFile{made: morning, zone: addis, loads: func(yield func(app.Listed, error) bool) {
		for yield(late(), nil) {
			read++
		}
	}}
	for takes := range 2 {
		if err := file.VisitDownloadShipmentsResponse(&gone{ResponseWriter: httptest.NewRecorder(), takes: takes}); err == nil {
			t.Errorf("no error after %d writes", takes)
		}
	}
	if read > 100 {
		t.Errorf("read %d loads for no one", read)
	}
}

func TestGetShipmentFilters(t *testing.T) {
	var got api.ShipmentFilters
	read(t, (&list{}).call(t, http.MethodGet, "/shipments/filters", ""), http.StatusOK, &got)
	if len(got.Statuses) != 8 || len(got.Priorities) != 3 || len(got.Towns) == 0 ||
		!slices.Equal(got.Drivers, []api.DriverFilter{{Id: driver, Name: "Abebe", Active: true}, {Name: "Bekele"}}) ||
		!slices.Equal(got.Vehicles, []api.VehicleRef{{Id: truck, Plate: "3-A1 AA"}}) {
		t.Errorf("answered %+v", got)
	}
}

func TestSavedViews(t *testing.T) {
	l := &list{}
	var views api.SavedViews
	read(t, l.call(t, http.MethodGet, "/views", ""), http.StatusOK, &views)
	if !slices.Equal(views.Views, []api.SavedView{{Id: truck, Name: "Late", Query: "tab=attention"}}) {
		t.Errorf("listed %+v", views)
	}
	var view api.SavedView
	read(t, l.call(t, http.MethodPost, "/views", `{"name":"Late","query":"?tab=active&to=+&page=3&colour=red&status=issue&status=delayed"}`), http.StatusCreated, &view)
	if want := [2]string{"Late", "status=issue&status=delayed&tab=active"}; l.saved != want || view.Query != want[1] || view.Id != truck {
		t.Errorf("saved %q, answered %+v", l.saved, view)
	}
	if w := l.call(t, http.MethodPost, "/views", `{"name":"Late","query":"tab=%"}`); w.Code != 400 || !strings.Contains(w.Body.String(), "Send the page's query string.") {
		t.Errorf("no query string: %d %s", w.Code, w.Body)
	}
	if w := l.call(t, http.MethodDelete, "/views/"+truck.String(), ""); w.Code != 200 || l.removed != truck {
		t.Errorf("removed %v: %d %s", l.removed, w.Code, w.Body)
	}
	if w := l.call(t, http.MethodDelete, "/views/late", ""); w.Code != 404 {
		t.Errorf("no such view: %d %s", w.Code, w.Body)
	}
}

// TestListFaults: what fails inside isn't told, and isn't answered as empty.
func TestListFaults(t *testing.T) {
	for what, requests := range map[string][]string{
		"List":          {"GET /shipments", "GET /shipments/board"},
		"Counts":        {"GET /shipments/board"},
		"LastPositions": {"GET /shipments/board"},
		"Names":         {"GET /shipments/filters"},
		"Views":         {"GET /views", "POST /views", "DELETE /views/" + truck.String()},
	} {
		for _, request := range requests {
			method, path, _ := strings.Cut(request, " ")
			l := &list{fails: map[string]error{what: errors.New("the database is down")}}
			if w := l.call(t, method, path, "{}"); w.Code != 500 || strings.Contains(w.Body.String(), "database") {
				t.Errorf("%s without %s: %d %s", request, what, w.Code, w.Body)
			}
		}
	}
}
