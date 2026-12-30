package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/app"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	addis   = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 30, 9, 30, 0, 0, addis)
	company = uuid.New()
	abebe   = uuid.New()
	errDown = errors.New("the connection was lost")
)

// played plays what the answers are made of, and keeps what it is asked.
type played struct {
	page  app.Page
	fails map[string]error
	// done are what of a new company's setting up is done.
	done bool

	asked app.Asked
	board string
}

func (p *played) of(tenantID uuid.UUID, what string) error {
	if tenantID != company {
		return errors.New("another company's")
	}
	return p.fails[what]
}

func (p *played) Build(_ context.Context, tenantID uuid.UUID, asked app.Asked) (app.Page, error) {
	p.asked = asked
	return p.page, p.of(tenantID, "Build")
}

func (p *played) Newest(_ context.Context, tenantID uuid.UUID, most int) ([]api.Alert, int, error) {
	return make([]api.Alert, most), 9, p.of(tenantID, "Newest")
}

type (
	playedLoads struct{ *played }
	playedCrew  struct{ *played }
)

func (p playedLoads) FillOverview(_ context.Context, by *identity.Principal, board string, out *api.Overview) error {
	p.board, out.Figures.Active, out.Setup.Shipment = board, 7, true
	return p.of(by.TenantID, "loads")
}

func (p playedCrew) FillOverview(_ context.Context, by *identity.Principal, out *api.Overview) error {
	out.Figures.OnDuty, out.Setup.Driver, out.Setup.Vehicle = 3, true, p.done
	return p.of(by.TenantID, "crew")
}

// newPlayed has a report of three days.
func newPlayed() *played {
	from := time.Date(2026, 12, 28, 0, 0, 0, 0, addis)
	trips := domain.Trips{Delivered: 3, WithDueTime: 3, OnTime: 2, Hours: 4.25}
	return &played{fails: map[string]error{}, page: app.Page{
		Report: domain.Report{
			Filter:  domain.Filter{Period: domain.Period{From: from, Until: from.AddDate(0, 0, 3)}},
			Summary: domain.Summary{Trips: trips, Booked: 4, WithProof: 6, Issues: 1, Cancelled: 5},
			Days: []domain.Column{
				{Start: from}, {Start: from.AddDate(0, 0, 1), Delivered: 3, OnTime: 2}, {Start: from.AddDate(0, 0, 2)},
			},
			Drivers: []domain.Driver{{Trips: trips, ID: abebe, Name: "=Abebe", Issues: 1}, {ID: company, Name: "Bekele"}},
			Routes:  []domain.Route{{Trips: trips, Origin: "Adama", Destination: "Hawassa"}, {Origin: "—", Destination: "Jimma"}},
			Customers: []domain.Customer{
				{Name: "+Hana", Phone: "0911223344", Booked: 4, Delivered: 3, LastBooked: now.Add(-9 * time.Hour)},
			},
			Cancellations: []domain.Cancellation{{Reason: "customer_request", Loads: 5, OnRoad: 1}},
		},
		Choices: []fleet.DriverName{{ID: abebe, Name: "Abebe"}},
		Presets: []domain.Preset{{Label: "Last 3 days", First: from, Last: from.AddDate(0, 0, 2)}},
	}}
}

// get is the answer to a request for path.
func (p *played) get(path string) *httptest.ResponseRecorder {
	h := New(Deps{
		Reports: p, Loads: playedLoads{p}, Crew: playedCrew{p}, Alerts: p, DriverApp: "https://kiflet.example/driver",
	})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /overview", ops.GetOverview)
	mux.HandleFunc("GET /reports", Asked(ops.GetReport))
	mux.HandleFunc("GET /reports.csv", Asked(ops.DownloadReport))
	r, w := httptest.NewRequest(http.MethodGet, path, http.NoBody), httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), &identity.Principal{TenantID: company})))
	return w
}

func read[T any](t *testing.T, w *httptest.ResponseRecorder) (out T) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("status %d, %v: %s", w.Code, err, w.Body)
	}
	return out
}

func TestGetReport(t *testing.T) {
	p := newPlayed()
	got := read[api.Report](t, p.get("/reports?from=2026-12-28&to=2026-12-30&origin=nazret&destination=Hawassa&driver="+abebe.String()))
	if p.asked != (app.Asked{From: "2026-12-28", To: "2026-12-30", DriverID: abebe, Origin: "nazret", Destination: "Hawassa"}) {
		t.Errorf("asked for %+v", p.asked)
	}
	if got.From.String() != "2026-12-28" || got.To.String() != "2026-12-30" || got.Group != "day" || len(got.Periods) != 3 ||
		got.Periods[1].Start.String() != "2026-12-29" || got.Periods[1].Delivered != 3 || got.Periods[1].OnTime != 2 {
		t.Errorf("the chart: %+v", got)
	}
	rate, hours := 2.0/3, 4.25
	if want := (api.ReportSummary{
		Booked: 4, Delivered: 3, OnTime: 2, WithDueTime: 3, OnTimeRate: &rate, AverageTransitHours: &hours,
		WithProof: 6, Issues: 1, Cancelled: 5,
	}); !reflect.DeepEqual(got.Summary, want) {
		t.Errorf("the summary: %+v", got.Summary)
	}
	if want := []api.ReportDriverRow{
		{Id: abebe, Name: "=Abebe", Delivered: 3, Issues: 1, OnTimeRate: &rate, AverageTransitHours: &hours},
		{Id: company, Name: "Bekele"},
	}; !reflect.DeepEqual(got.Drivers, want) {
		t.Errorf("the drivers: %+v", got.Drivers)
	}
	if want := (api.ReportRouteRow{
		Origin: "Adama", Destination: "Hawassa", Delivered: 3, OnTimeRate: &rate, AverageTransitHours: &hours,
	}); !reflect.DeepEqual(got.Routes[0], want) {
		t.Errorf("a route: %+v", got.Routes[0])
	}
	if c := got.Customers[0]; c.Name != "+Hana" || c.Phone != "0911223344" || c.Shipments != 4 || c.Delivered != 3 || !c.LastShipmentAt.Equal(now.Add(-9*time.Hour)) {
		t.Errorf("a customer: %+v", c)
	}
	if c := got.Cancellations[0]; c.Reason.Code != "customer_request" || c.Reason.Label == c.Reason.Code || c.Cancelled != 5 || c.AfterDeparture != 1 {
		t.Errorf("a cancellation: %+v", c)
	}
	if got.Presets[0].Label != "Last 3 days" || got.Presets[0].To.String() != "2026-12-30" || got.Options.Drivers[0].Name != "Abebe" || len(got.Options.Towns) < 20 {
		t.Errorf("to choose from: %+v, %+v", got.Presets, got.Options)
	}
	if months := read[api.Report](t, p.get("/reports?group=month")); months.Group != "month" || len(months.Periods) != 1 || months.Periods[0].Delivered != 3 {
		t.Errorf("by month: %+v", months.Periods)
	}
}

func TestReportWithNothing(t *testing.T) {
	p := newPlayed()
	p.page.Report = domain.Report{Filter: p.page.Filter}
	p.page.Choices, p.page.Presets = nil, nil
	if w := p.get("/reports"); w.Code != http.StatusOK || strings.Contains(w.Body.String(), `rows":null`) ||
		!strings.Contains(w.Body.String(), `"periods":[]`) || !strings.Contains(w.Body.String(), `"on_time_rate":null`) {
		t.Errorf("status %d: %s", w.Code, w.Body)
	}
}

func TestReportRefused(t *testing.T) {
	p := newPlayed()
	if w := p.get("/reports?driver=nobody"); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), `"driver":"Choose one of your drivers."`) {
		t.Errorf("what isn't a driver: %d %s", w.Code, w.Body)
	}
	if w := p.get("/reports?driver="); w.Code != http.StatusOK {
		t.Errorf("no driver chosen: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/reports.csv", "/reports.csv?section=", "/reports.csv?section=secrets"} {
		if w := p.get(path); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"section":"Choose one of the report's tables."`) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	p.fails["Build"] = errDown
	for _, path := range []string{"/reports", "/reports.csv?section=daily"} {
		if w := p.get(path); w.Code != http.StatusInternalServerError {
			t.Errorf("%s when it fails: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestDownloadReport(t *testing.T) {
	for query, want := range map[string]struct{ name, body string }{
		"section=daily":             {"deliveries-per-day", "Day,Delivered,On time\n2026-12-28,0,0\n2026-12-29,3,2\n2026-12-30,0,0\n"},
		"section=daily&group=week":  {"deliveries-per-week", "Week starting,Delivered,On time\n2026-12-28,3,2\n"},
		"section=daily&group=month": {"deliveries-per-month", "Month,Delivered,On time\n2026-12,3,2\n"},
		"section=drivers":           {"drivers", "Driver,Delivered,On time %,Average transit (h),Issues\n'=Abebe,3,66.7,4.2,1\nBekele,0,,,0\n"},
		"section=routes":            {"routes", "Origin,Destination,Delivered,On time %,Average transit (h)\nAdama,Hawassa,3,66.7,4.2\n—,Jimma,0,,\n"},
		"section=customers":         {"customers", "Customer,Phone,Shipments,Delivered,Last shipment\n'+Hana,0911223344,4,3,2026-12-30\n"},
		"section=cancellations":     {"cancellations", "Reason,Cancelled,After departure\nCustomer request,5,1\n"},
	} {
		w := newPlayed().get("/reports.csv?" + query)
		if got := w.Body.String(); w.Code != http.StatusOK || got != "\ufeff"+want.body {
			t.Errorf("%s: %d\n%s\nwant\n%s", query, w.Code, got, want.body)
		}
		h, file := w.Header(), `attachment; filename="report-`+want.name+`-2026-12-28-to-2026-12-30.csv"`
		if h.Get("Content-Disposition") != file || h.Get("Content-Type") != "text/csv; charset=utf-8" || h.Get("Cache-Control") != "" {
			t.Errorf("%s: %v", query, h)
		}
	}
}

// full takes so many writes, and then no more.
type full struct {
	*httptest.ResponseRecorder
	takes int
}

func (f *full) Write(b []byte) (int, error) {
	if f.takes--; f.takes < 0 {
		return 0, errDown
	}
	return f.ResponseRecorder.Write(b)
}

func TestDownloadCutShort(t *testing.T) {
	long := table{columns: []string{"Driver"}, rows: [][]string{{strings.Repeat("a", 5000)}, {strings.Repeat("a", 5000)}}}
	for _, takes := range []int{0, 1, 2} {
		w := &full{ResponseRecorder: httptest.NewRecorder(), takes: takes}
		if err := long.VisitDownloadReportResponse(w); !errors.Is(err, errDown) {
			t.Errorf("after %d writes: %v", takes, err)
		}
	}
}

func TestGetOverview(t *testing.T) {
	p := newPlayed()
	got := read[api.Overview](t, p.get("/overview?board=waiting"))
	if p.board != "waiting" || got.Figures.Active != 7 || got.Figures.OnDuty != 3 || len(got.Alerts) != 4 || got.OpenAlerts != 9 {
		t.Errorf("the overview of %q: %+v", p.board, got)
	}
	want := &api.OverviewSetup{Shipment: true, Driver: true, DriverAppUrl: "https://kiflet.example/driver"}
	if !reflect.DeepEqual(got.Setup, want) {
		t.Errorf("a company without a vehicle has still to do: %+v", got.Setup)
	}
	p.done = true
	if got := read[api.Overview](t, p.get("/overview")); got.Setup != nil || p.board != "" {
		t.Errorf("a company that is set up has still to do: %+v", got.Setup)
	}
	for _, what := range []string{"loads", "crew", "Newest"} {
		p := newPlayed()
		p.fails[what] = errDown
		if w := p.get("/overview"); w.Code != http.StatusInternalServerError {
			t.Errorf("without its %s: %d", what, w.Code)
		}
	}
}
