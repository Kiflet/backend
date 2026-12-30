package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	eat     = time.FixedZone("EAT", 3*60*60)
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, eat)
	company = uuid.New()
	load    = shipments.Shipment{ID: uuid.New(), TenantID: company, TrackingNumber: "ET-20261230-AAAAAAAAAA"}
	errDown = errors.New("the connection was lost")
)

// played plays the use cases: it answers with what it is given.
type played struct {
	trail  []domain.Position
	capped bool
	fleet  domain.Fleet
	fails  error
}

func (p *played) Find(_ context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error) {
	if tenantID != company || ref != load.TrackingNumber {
		return shipments.Shipment{}, shipments.ErrNoShipment
	}
	return load, nil
}

func (p *played) Trail(_ context.Context, of shipments.Shipment) ([]domain.Position, bool, error) {
	if of.ID != load.ID {
		return nil, false, errors.New("another load's")
	}
	return p.trail, p.capped, p.fails
}

func (p *played) Every(ctx context.Context, of shipments.Shipment) ([]domain.Position, error) {
	trail, _, err := p.Trail(ctx, of)
	return trail, err
}

func (p *played) Fleet(_ context.Context, tenantID uuid.UUID) (domain.Fleet, error) {
	if tenantID != company {
		return domain.Fleet{}, errors.New("another company's")
	}
	return p.fleet, p.fails
}

// ask sends an operation a request of the company's office, to be answered on w.
func (p *played) ask(w http.ResponseWriter, path string) {
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(Deps{
		Loads: p, Trips: p, Map: p, Now: func() time.Time { return now }, Zone: eat,
	})}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Get("/shipments/{ref}/trail", ops.GetShipmentTrail)
	r.Get("/shipments/{ref}/positions", ops.ListShipmentPositions)
	r.Get("/shipments/{ref}/positions.csv", ops.DownloadShipmentPositions)
	r.Get("/map/fleet", ops.GetFleetMap)
	q := httptest.NewRequest(http.MethodGet, path, nil)
	r.ServeHTTP(w, q.WithContext(identity.WithActor(q.Context(), identity.Actor{TenantID: company})))
}

// get is the answer to a request, read into out.
func (p *played) get(t *testing.T, path string, out any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	p.ask(w, path)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v in %q", path, err, w.Body)
		}
	}
	return w
}

// of is the path of an operation about the load.
func of(what string) string { return "/shipments/" + load.TrackingNumber + "/" + what }

// position is one some minutes ago.
func position(ago int, lat float64) domain.Position {
	return domain.Position{Lat: lat, Lng: 39.27, At: now.Add(-time.Duration(ago) * time.Minute)}
}

func TestTrail(t *testing.T) {
	p := &played{capped: true, trail: []domain.Position{position(150, 8), position(60, 9), position(59, 9.001)}}
	var got api.Trail
	res := p.get(t, of("trail"), &got)
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" || !got.Capped || len(got.Points) != 3 ||
		!slices.Equal(got.Points[1], []float64{9, 39.27}) || !slices.Equal(got.Gaps, []api.TrailGap{{At: 1, Minutes: 90}}) {
		t.Errorf("status %d, %+v", res.Code, got)
	}
	p = &played{}
	if res := p.get(t, of("trail"), nil); strings.TrimSpace(res.Body.String()) != `{"capped":false,"gaps":[],"points":[]}` {
		t.Errorf("a load that wasn't seen: %s", res.Body)
	}
}

func TestPositions(t *testing.T) {
	last := position(1, 9)
	// As they are kept, in fewer digits than JSON would give them.
	last.Accuracy, last.Speed, last.Battery = new(12.449999809265137), new(42.29999923706055), new(81)
	p := &played{trail: append(slices.Repeat([]domain.Position{position(5, 8)}, 250), last)}
	var got api.TripPositions
	p.get(t, of("positions"), &got)
	if got.Total != 251 || got.Capped || len(got.Positions) != 200 {
		t.Fatalf("%d of %d positions, capped %t", len(got.Positions), got.Total, got.Capped)
	}
	if at := got.Positions[0]; at.Lat != 9 || at.Lng != 39.27 || *at.AccuracyM != 12.4 || *at.SpeedKph != 42.3 || *at.Battery != 81 || at.At != last.At.UTC() {
		t.Errorf("the newest is %+v", at)
	}
	if at := got.Positions[1]; at.AccuracyM != nil || at.SpeedKph != nil || at.Battery != nil {
		t.Errorf("a phone that didn't say: %+v", at)
	}
	if p.trail[250] != last {
		t.Error("the trail itself was turned round")
	}
	if res := (&played{}).get(t, of("positions"), nil); strings.TrimSpace(res.Body.String()) != `{"capped":false,"positions":[],"total":0}` {
		t.Errorf("a load that wasn't seen: %s", res.Body)
	}
}

func TestPositionsFile(t *testing.T) {
	first, last := position(2, 8.5), position(1, 9)
	// As they are kept, in fewer digits than 12.45 and 42.3 need.
	last.Accuracy, last.Speed, last.Battery = new(12.449999809265137), new(42.29999923706055), new(0)
	p := &played{trail: []domain.Position{first, last}}
	res := p.get(t, of("positions.csv"), nil)
	want := "\ufeffRecorded,Latitude,Longitude,Accuracy (m),Speed (km/h),Battery (%),Kind\n" +
		"2026-12-30 11:58:00,8.500000,39.270000,,,,gps_ping\n" +
		"2026-12-30 11:59:00,9.000000,39.270000,12.45,42.3,0,gps_ping\n"
	if res.Body.String() != want {
		t.Errorf("the file is\n%s\nwant\n%s", res.Body, want)
	}
	if h := res.Header(); h.Get("Content-Type") != "text/csv; charset=utf-8" || h.Get("Cache-Control") != "" ||
		h.Get("Content-Disposition") != `attachment; filename="ET-20261230-AAAAAAAAAA-locations.csv"` {
		t.Errorf("headers: %v", h)
	}
}

// lost is a connection that takes so many bytes of an answer and no more.
type lost struct {
	*httptest.ResponseRecorder
	takes int
}

func (l *lost) Write(b []byte) (int, error) {
	if l.takes -= len(b); l.takes < 0 {
		return 0, errDown
	}
	return l.ResponseRecorder.Write(b)
}

// A file that can't be written to its end is cut off, so that a browser doesn't keep a
// part of it as if it were all.
func TestPositionsFileCutOff(t *testing.T) {
	for name, takes := range map[string]int{"at its start": 0, "in its rows": 100} {
		p := &played{trail: slices.Repeat([]domain.Position{position(1, 9)}, 1000)}
		func() {
			defer func() {
				if stopped, _ := recover().(error); !errors.Is(stopped, http.ErrAbortHandler) {
					t.Errorf("%s: %v, want the connection cut", name, stopped)
				}
			}()
			p.ask(&lost{httptest.NewRecorder(), takes}, of("positions.csv"))
		}()
	}
}

func TestFleetMap(t *testing.T) {
	driver, due := uuid.New(), now.Add(-time.Minute)
	p := &played{fleet: domain.Fleet{
		Home: "adama",
		Drivers: []domain.Driver{
			{
				ID: driver, Name: "Abebe Kebede", Phone: "0911000001", Lat: 8.54, Lng: 39.27, Speed: 61.5, Battery: new(80),
				At: now.Add(-time.Minute), SyncedAt: &now, Paused: true,
			},
			{ID: uuid.New(), Name: "Hana Girma", Lat: 5, Lng: 47.5, At: now.Add(-5 * time.Hour)},
		},
		Loads: []domain.Load{
			{
				ID: load.ID, TrackingNumber: "ET-1", Status: "in_transit", Priority: "high", Customer: "Abay Traders",
				From: domain.Place{Town: "Addis Ababa", Lat: new(9.03), Lng: new(38.74)}, To: domain.Place{Town: "Adama", Lat: new(8.54), Lng: new(39.27)},
				Due: &due, DriverID: &driver, DriverName: "Abebe Kebede", Progress: new(50),
			},
			{ID: uuid.New(), Status: "assigned"},
		},
	}}
	var got api.FleetMap
	if res := p.get(t, "/map/fleet", &got); res.Code != http.StatusOK || len(got.Drivers) != 2 || len(got.Shipments) != 2 {
		t.Fatalf("status %d: %s", res.Code, res.Body)
	}
	if d := got.Drivers[0]; d.Id != driver || d.Name != "Abebe Kebede" || *d.Phone != "0911000001" || d.Lat != 8.54 || d.Lng != 39.27 || d.SpeedKph != 61.5 || *d.Battery != 80 ||
		d.At != now.Add(-time.Minute).UTC() || *d.LastSyncAt != now.UTC() || !d.Paused || d.PowerSaving || d.Region != "Oromia" || d.Connection != (api.CodeLabel{Code: "live", Label: "Online now"}) {
		t.Errorf("the driver is %+v", d)
	}
	if d := got.Drivers[1]; d.Phone != nil || d.Battery != nil || d.LastSyncAt != nil || d.Region != "" || d.Connection.Code != "offline" {
		t.Errorf("one we know little of: %+v", d)
	}
	if l := got.Shipments[0]; l.Id != load.ID || l.TrackingNumber != "ET-1" || l.Status != (api.CodeLabel{Code: "in_transit", Label: "In transit"}) ||
		l.Priority != (api.CodeLabel{Code: "high", Label: "High"}) || l.Customer != "Abay Traders" || *l.Origin.Town != "Addis Ababa" || *l.Origin.Lat != 9.03 ||
		*l.Destination.Town != "Adama" || *l.Destination.Lng != 39.27 || *l.Due != due.UTC() || !l.Late || *l.Progress != 50 ||
		*l.DriverId != driver || *l.DriverName != "Abebe Kebede" || !slices.Equal(l.Regions, []string{"Addis Ababa", "Oromia"}) {
		t.Errorf("the load is %+v", l)
	}
	if l := got.Shipments[1]; l.Origin.Town != nil || l.Due != nil || l.Late || l.Progress != nil || l.DriverId != nil || l.DriverName != nil || l.Regions == nil {
		t.Errorf("one we know little of: %+v", l)
	}
	if got.Center != (api.MapCenter{Lat: 8.54, Lng: 39.27, Zoom: 8}) {
		t.Errorf("it opens at %+v, want at the company's town", got.Center)
	}
	if n := slices.IndexFunc(got.Regions, func(r api.MapRegion) bool { return r.Name == "Oromia" }); n < 0 || got.Regions[n].Bounds[0][0] >= got.Regions[n].Bounds[1][0] || got.Regions[n].Bounds[0][1] >= got.Regions[n].Bounds[1][1] {
		t.Errorf("its regions are %+v", got.Regions)
	}

	// Nothing on it, and no town that we know.
	var empty api.FleetMap
	if res := (&played{}).get(t, "/map/fleet", &empty); empty.Drivers == nil || empty.Shipments == nil || empty.Center != (api.MapCenter{Lat: 9, Lng: 39.5, Zoom: 6}) {
		t.Errorf("an empty map: %s", res.Body)
	}
}

func TestRefused(t *testing.T) {
	for _, path := range []string{of("trail"), of("positions"), of("positions.csv"), "/map/fleet"} {
		if res := (&played{fails: errDown}).get(t, path, nil); res.Code != http.StatusInternalServerError || strings.Contains(res.Body.String(), errDown.Error()) {
			t.Errorf("%s without the database: %d %s", path, res.Code, res.Body)
		}
	}
	for _, what := range []string{"trail", "positions", "positions.csv"} {
		if res := (&played{}).get(t, "/shipments/ET-1/"+what, nil); res.Code != http.StatusNotFound {
			t.Errorf("%s of a load that isn't there: %d", what, res.Code)
		}
	}
}
