package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

var (
	company = uuid.New()
	driver  = uuid.New()
	truck   = uuid.New()
	morning = time.Date(2026, 12, 30, 5, 0, 0, 0, time.UTC)
)

// office is the use cases, played: it answers with one load, and remembers what
// it was asked.
type office struct {
	load  shipments.Shipment
	fails error // of what changes something

	by       identity.Actor
	booked   domain.Booking
	became   domain.Booking // once a change is applied to what was booked
	crew     app.Crew
	expected versions.Expected
	did      string
	asked    shipments.StatusChange
	wrote    [3]string // to whom, what, and whether by SMS
	ids      []uuid.UUID
	trip     [3]string
	options  uuid.UUID
	file     string
}

func booked() *office {
	return &office{
		load: shipments.Shipment{
			ID: uuid.New(), TenantID: company, TrackingNumber: "ET-20261229-AAAAAAAAAA", Version: 4,
			Status: domain.StatusPending, Priority: domain.PriorityNormal,
		},
		booked: domain.Booking{
			Priority: domain.PriorityHigh, Origin: domain.Place{Town: "Adama"}, Customer: domain.Party{Name: "Hana"},
			Receiver: domain.Party{Name: "Lakeside"}, Cargo: domain.Cargo{Description: "Cement", Pieces: 4},
			Instructions: "Call first", Pickup: &morning, Due: &morning,
		},
	}
}

func (o *office) Load(context.Context, uuid.UUID, uuid.UUID) (shipments.Shipment, error) {
	return o.load, nil
}

func (o *office) Find(_ context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error) {
	if tenantID != company || ref != o.load.TrackingNumber {
		return shipments.Shipment{}, shipments.ErrNoShipment
	}
	return o.load, nil
}

func (o *office) Book(
	_ context.Context, by identity.Actor, b domain.Booking, crew app.Crew,
) (shipments.Shipment, error) {
	o.by, o.booked, o.crew = by, b, crew
	return o.load, o.fails
}

func (o *office) Edit(_ context.Context, by identity.Actor, e app.Edit) (shipments.Shipment, error) {
	o.by, o.expected, o.became = by, e.Expected, o.booked
	e.Apply(&o.became)
	return o.load, errors.Join(o.fails, e.Expected.Check(o.load.Version))
}

func (o *office) Estimate(_ context.Context, _ uuid.UUID, from, to, leaves string) (domain.Estimate, error) {
	o.trip = [3]string{from, to, leaves}
	return domain.Estimate{RoadKM: 99, Hours: 2.5, Leaves: morning, Arrives: morning.Add(150 * time.Minute)}, o.fails
}

func (o *office) Options(_ context.Context, _, id uuid.UUID) (app.Options, error) {
	o.options = id
	tanker, plain := fleet.Vehicle{ID: truck}, fleet.Vehicle{}
	tanker.Plate, tanker.Type, tanker.CapacityKg = "3-A1 AA", "tanker", 9000
	plain.Plate = "3-A2 AA"
	return app.Options{
		Company: tenancy.Company{Settings: tenancy.Settings{MaxActivePerDriver: 2, RegionCity: "Adama", SMSOnCreated: true}},
		Drivers: []app.DriverChoice{
			{DriverToAssign: fleet.DriverToAssign{Driver: fleet.Driver{ID: driver, Name: "Abebe", VehicleID: &truck}, Loads: 1}},
			{DriverToAssign: fleet.DriverToAssign{Driver: fleet.Driver{Name: "Bekele"}}, CannotTake: domain.CannotTakeLicence},
		},
		Vehicles: []fleet.Vehicle{tanker, plain},
	}, o.fails
}

func (o *office) Company(context.Context, uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{Settings: tenancy.Settings{SMSOnCreated: true}}, o.fails
}

func (o *office) CheckImport(file []byte) (domain.Import, error) {
	o.file = string(file)
	return domain.Import{
		Bad: 1,
		Rows: []domain.ImportRow{
			{Line: 2, Booking: domain.Booking{Origin: domain.Place{Town: "Adama"}, Pickup: &morning}},
			{Line: 3, Problems: []domain.ImportProblem{{Column: "Customer", Message: "Enter it."}, {Message: "Too long."}}},
		},
	}, o.fails
}

func (o *office) BookImport(_ context.Context, by identity.Actor, file []byte) ([]shipments.Shipment, error) {
	o.by, o.file = by, string(file)
	return []shipments.Shipment{o.load}, o.fails
}

func (o *office) change(
	did string, by identity.Actor, expected versions.Expected, crew app.Crew,
) (shipments.Shipment, error) {
	o.did, o.by, o.expected, o.crew = did, by, expected, crew
	return o.load, errors.Join(o.fails, expected.Check(o.load.Version))
}

func (o *office) Assign(
	_ context.Context, by identity.Actor, _ uuid.UUID, expected versions.Expected, crew app.Crew,
) (shipments.Shipment, error) {
	return o.change("assign", by, expected, crew)
}

func (o *office) Unassign(
	_ context.Context, by identity.Actor, _ uuid.UUID, expected versions.Expected,
) (shipments.Shipment, error) {
	return o.change("unassign", by, expected, app.Crew{})
}

func (o *office) Reopen(
	_ context.Context, by identity.Actor, _ uuid.UUID, expected versions.Expected,
) (shipments.Shipment, error) {
	return o.change("reopen", by, expected, app.Crew{})
}

func (o *office) AssignMany(
	_ context.Context, by identity.Actor, ids []uuid.UUID, crew app.Crew,
) ([]app.Assigned, error) {
	o.by, o.ids, o.crew = by, ids, crew
	return []app.Assigned{
		{ID: o.load.ID, TrackingNumber: o.load.TrackingNumber}, {ID: uuid.New(), Refused: &apperror.Error{Kind: apperror.KindNotFound, Message: "Shipment not found."}},
	}, o.fails
}

func (o *office) Change(
	_ context.Context, by identity.Actor, _ uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
) (shipments.Shipment, error) {
	o.asked = asked
	return o.change("move", by, expected, app.Crew{})
}

func (o *office) Cancel(
	_ context.Context, by identity.Actor, _ uuid.UUID, expected versions.Expected, reason, note string,
) (shipments.Shipment, error) {
	o.asked = shipments.StatusChange{Status: "cancelled", Reason: reason, Note: note}
	return o.change("cancel", by, expected, app.Crew{})
}

func (o *office) Add(_ context.Context, _ identity.Actor, _ uuid.UUID, note string) error {
	o.wrote = [3]string{"office", note, "false"}
	return o.fails
}

func (o *office) WriteToDriver(
	_ context.Context, _ identity.Actor, _ uuid.UUID, message string, bySMS bool,
) (bool, error) {
	o.wrote = [3]string{"driver", message, strconv.FormatBool(bySMS)}
	return bySMS, o.fails
}

// call sends the operations a request, from someone in the office, as call does.
func (o *office) call(t *testing.T, method, path, body string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, New(Deps{
		Bookings: o, Imports: o, Assignments: o, Moves: o, Notes: o, Site: "https://kiflet.example",
	}), method, path, body, header)
}

func call(t *testing.T, h *Handler, method, path, body string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, apihttp.MaxBody)
			next.ServeHTTP(w, r)
		})
	})
	r.Post("/shipments", ops.CreateShipment)
	r.With(apihttp.ReadablePages).Get("/shipments", ops.ListShipments)
	r.With(apihttp.ReadablePages).Get("/shipments/board", ops.GetShipmentBoard)
	r.Get("/shipments.csv", ops.DownloadShipments)
	r.Get("/shipments/filters", ops.GetShipmentFilters)
	r.Get("/views", ops.ListViews)
	r.Post("/views", ops.SaveView)
	r.Delete("/views/{id}", ops.DeleteView)
	r.Get("/shipments/{ref}/documents", ops.ListShipmentDocuments)
	r.Post("/shipments/{ref}/documents", ops.AddShipmentDocument)
	r.Get("/shipments/{ref}/documents/{document}", ops.GetShipmentDocument)
	r.Delete("/shipments/{ref}/documents/{document}", ops.DeleteShipmentDocument)
	r.Get("/shipments/{ref}/charges", ops.ListShipmentCharges)
	r.Post("/shipments/{ref}/charges", ops.AddShipmentCharge)
	r.Delete("/shipments/{ref}/charges/{charge}", ops.DeleteShipmentCharge)
	r.Get("/shipments/options", ops.GetShipmentOptions)
	r.Post("/shipments/assign", ops.AssignShipments)
	r.Get("/shipments/import", ops.GetImportGuide)
	r.Get("/shipments/import/template.csv", ops.DownloadImportTemplate)
	r.Post("/shipments/import/check", ops.CheckImport)
	r.Post("/shipments/import", ops.ConfirmImport)
	r.Get("/shipments/{ref}", ops.GetShipment)
	r.Get("/shipments/{ref}/overview", ops.GetShipmentOverview)
	r.Get("/shipments/{ref}/waybill", ops.GetWaybill)
	r.Get("/shipments/{ref}/events", ops.ShipmentEvents)
	r.Get("/shipments/{ref}/timeline", ops.GetShipmentTimeline)
	r.Patch("/shipments/{ref}", ops.UpdateShipment)
	r.Post("/shipments/{ref}/assign", ops.AssignShipment)
	r.Post("/shipments/{ref}/reopen", ops.ReopenShipment)
	r.Post("/shipments/{ref}/status", ops.ChangeShipmentStatus)
	r.Post("/shipments/{ref}/cancel", ops.CancelShipment)
	r.Post("/shipments/{ref}/notes", ops.AddShipmentNote)
	r.Get("/estimate", ops.GetEstimate)

	p := &identity.Principal{UserID: uuid.New(), TenantID: company, Role: "dispatcher"}
	ctx := identity.WithActor(identity.WithPrincipal(t.Context(), p), p.Actor(identity.SourceDashboard, "10.0.0.1", "test"))
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if strings.Contains(path, "import") {
		req.Header.Set("Content-Type", "text/csv")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func (o *office) path(rest string) string { return "/shipments/" + o.load.TrackingNumber + rest }

// read reads an answer into v, when it has the status it should.
func read(t *testing.T, w *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("answered %d %s, want %d", w.Code, w.Body, status)
	}
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
}

const booking = `{"origin":{"city":"Addis Ababa","address":"Kality","lat":8.98,"lng":38.75},
	"destination":{"city":"Hawassa"},"customer":{"name":"Hana","phone":"0911223344"}`

func TestCreateShipment(t *testing.T) {
	o := booked()
	w := o.call(t, http.MethodPost, "/shipments", booking+`,"receiver":{"name":"Lakeside","phone":"0913220011"},
		"priority":"urgent","cargo":{"description":"Cement","weight_kg":4000,"value_santim":125050,"pieces":80,"unit":"bags"},
		"instructions":"Call first","planned_pickup":"2026-12-30T08:00:00+03:00","estimated_delivery":null,
		"driver_id":" ","vehicle_id":"`+truck.String()+`"}`, http.Header{"Accept-Language": {"am"}})
	var got shipments.JSON
	read(t, w, http.StatusCreated, &got)
	if got.ID != o.load.ID || got.Status.Label == "" || got.Status.Label == "Pending" ||
		!strings.HasPrefix(got.TrackingURL, "https://kiflet.example/") {
		t.Errorf("answered %+v", got)
	}
	if h := w.Header(); h.Get("ETag") != `"4"` || h.Get("Location") != "/api/v1/shipments/ET-20261229-AAAAAAAAAA" {
		t.Errorf("headers: %v", h)
	}
	want := domain.Booking{
		Priority:    domain.PriorityUrgent,
		Origin:      domain.Place{Town: "Addis Ababa", Address: "Kality", Pin: &domain.Pin{Lat: 8.98, Lng: 38.75}},
		Destination: domain.Place{Town: "Hawassa"},
		Customer:    domain.Party{Name: "Hana", Phone: "0911223344"},
		Receiver:    domain.Party{Name: "Lakeside", Phone: "0913220011"},
		Cargo:       domain.Cargo{Description: "Cement", WeightKg: 4000, Value: "1250.50", Pieces: 80, Unit: "bags"},
	}
	b := o.booked
	if !b.Pickup.Equal(morning) || b.Due != nil || *b.Origin.Pin != *want.Origin.Pin || b.Priority != want.Priority ||
		b.Customer != want.Customer || b.Receiver != want.Receiver || b.Cargo != want.Cargo || b.Instructions != "Call first" {
		t.Errorf("booked %+v, want %+v", b, want)
	}
	if o.crew != (app.Crew{VehicleID: truck.String()}) || o.by.TenantID != company {
		t.Errorf("for %+v, by %+v", o.crew, o.by)
	}
}

func TestCreateShipmentRefused(t *testing.T) {
	for name, c := range map[string]struct {
		body   string
		status int
		says   string
	}{
		"a misspelt field": {booking + `,"instrutions":"Call first"}`, 400, `doesn't know: \"instrutions\"`},
		"not JSON":         {booking, 400, "not valid JSON"},
		"too large":        {booking + `,"instructions":"` + strings.Repeat("x", apihttp.MaxBody) + `"}`, 413, "(64 KB)"},
	} {
		if w := booked().call(t, http.MethodPost, "/shipments", c.body, nil); w.Code != c.status || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	o := booked()
	o.fails = apperror.Forbidden("Your subscription has lapsed.")
	if w := o.call(t, http.MethodPost, "/shipments", booking+`}`, nil); w.Code != http.StatusForbidden {
		t.Errorf("refused: %d %s", w.Code, w.Body)
	}
}

func TestUpdateShipment(t *testing.T) {
	o := booked()
	var got shipments.JSON
	read(t, o.call(t, http.MethodPatch, o.path(""), `{}`, http.Header{"If-Match": {`"4"`}}), http.StatusOK, &got)
	if was, is := o.booked, o.became; is.Priority != was.Priority || is.Origin != was.Origin || is.Customer != was.Customer ||
		is.Receiver != was.Receiver || is.Cargo != was.Cargo || is.Due != was.Due || is.Instructions != was.Instructions {
		t.Errorf("a change to nothing made it %+v", is)
	}

	read(t, o.call(t, http.MethodPatch, o.path(""), `{"origin":{"city":"Hawassa"},"destination":{"city":"Adama"},
		"customer":{"name":"Sara","phone":"1"},"receiver":null,"cargo":{"unit":"bags"},"instructions":"",
		"planned_pickup":null,"estimated_delivery":null,"priority":"normal"}`, nil), http.StatusOK, &got)
	if b := o.became; b.Origin.Town != "Hawassa" || b.Destination.Town != "Adama" || b.Customer.Name != "Sara" ||
		b.Receiver != (domain.Party{}) || b.Cargo != (domain.Cargo{Unit: "bags"}) || b.Instructions != "" ||
		b.Pickup != nil || b.Due != nil || b.Priority != domain.PriorityNormal {
		t.Errorf("a change to everything made it %+v", b)
	}

	if w := o.call(t, http.MethodPatch, o.path(""), `{"driver_id":"x"}`, nil); w.Code != 400 || !strings.Contains(w.Body.String(), "/assign") {
		t.Errorf("a driver: %d %s", w.Code, w.Body)
	}
	if w := o.call(t, http.MethodPatch, "/shipments/ET-1", `{}`, nil); w.Code != 404 {
		t.Errorf("no such load: %d %s", w.Code, w.Body)
	}
}

// TestAnotherCopy: whoever changed a load from a copy that isn't current is
// answered with the load as it is.
func TestAnotherCopy(t *testing.T) {
	o := booked()
	for _, c := range [][3]string{
		{http.MethodPatch, "", `{}`}, {http.MethodPost, "/assign", `{}`}, {http.MethodPost, "/reopen", ""},
		{http.MethodPost, "/status", `{"status":"arrived"}`}, {http.MethodPost, "/cancel", `{"reason":"other"}`},
	} {
		w := o.call(t, c[0], o.path(c[1]), c[2], http.Header{"If-Match": {`"3"`}})
		var got struct {
			Error   apihttp.Failure `json:"error"`
			Current shipments.JSON  `json:"current"`
		}
		read(t, w, http.StatusPreconditionFailed, &got)
		if got.Error.Code != "version_mismatch" || got.Current.ID != o.load.ID || w.Header().Get("ETag") != `"4"` {
			t.Errorf("%s%s: %s", c[0], c[1], w.Body)
		}
	}
}

func TestAssignShipment(t *testing.T) {
	for name, c := range map[string]struct {
		body, did string
		crew      app.Crew
	}{
		"a driver":       {`{"driver_id":"abc"}`, "assign", app.Crew{DriverID: "abc"}},
		"with a vehicle": {`{"driver_id":"abc","vehicle_id":"def"}`, "assign", app.Crew{DriverID: "abc", VehicleID: "def"}},
		"no vehicle":     {`{"driver_id":"abc","vehicle_id":""}`, "assign", app.Crew{DriverID: "abc"}},
		"nobody":         {`{"driver_id":null}`, "unassign", app.Crew{}},
		"nothing":        {`{}`, "unassign", app.Crew{}},
	} {
		o := booked()
		w := o.call(t, http.MethodPost, o.path("/assign"), c.body, http.Header{"If-Match": {`"4"`}})
		if w.Code != http.StatusOK || o.did != c.did || o.crew != c.crew || !slices.Equal(o.expected, versions.Expected{4}) {
			t.Errorf("%s: %d, %s to %+v", name, w.Code, o.did, o.crew)
		}
	}
	o := booked()
	if w := o.call(t, http.MethodPost, "/shipments/ET-1/assign", `{}`, nil); w.Code != 404 {
		t.Errorf("no such load: %d", w.Code)
	}
	if w := o.call(t, http.MethodPost, "/shipments/ET-1/reopen", ``, nil); w.Code != 404 {
		t.Errorf("no such load to reopen: %d", w.Code)
	}
	if w := o.call(t, http.MethodPost, o.path("/reopen"), ``, nil); w.Code != 200 || o.did != "reopen" {
		t.Errorf("reopen: %d, %s", w.Code, o.did)
	}
	if w := o.call(t, http.MethodPost, o.path("/assign"), `{"driver":"abc"}`, nil); w.Code != 400 {
		t.Errorf("a misspelt field: %d %s", w.Code, w.Body)
	}
}

func TestMoveShipment(t *testing.T) {
	for name, c := range map[string]struct {
		path, body string
		asked      shipments.StatusChange
	}{
		"a delay":          {"/status", `{"status":"delayed","reason":"weather","note":"Rain"}`, shipments.StatusChange{Status: "delayed", Reason: "weather", Note: "Rain"}},
		"an arrival":       {"/status", `{"status":"arrived"}`, shipments.StatusChange{Status: "arrived"}},
		"a cancelled load": {"/cancel", `{"reason":"other","note":"Lost"}`, shipments.StatusChange{Status: "cancelled", Reason: "other", Note: "Lost"}},
	} {
		o := booked()
		w := o.call(t, http.MethodPost, o.path(c.path), c.body, http.Header{"If-Match": {`"4"`}})
		if w.Code != http.StatusOK || o.asked != c.asked || !slices.Equal(o.expected, versions.Expected{4}) || w.Header().Get("ETag") != `"4"` {
			t.Errorf("%s: %d, %+v", name, w.Code, o.asked)
		}
	}
	o := booked()
	o.fails = shipments.ErrSameStatus
	if w := o.call(t, http.MethodPost, o.path("/status"), `{"status":"pending"}`, nil); w.Code != http.StatusOK {
		t.Errorf("as it is already: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{o.path("/status"), `{"status":"flying"}`, 400},
		{o.path("/cancel"), `{"because":"other"}`, 400},
		{"/shipments/ET-1/status", `{"status":"arrived"}`, 404},
		{"/shipments/ET-1/cancel", `{"reason":"other"}`, 404},
	} {
		o := booked()
		if w := o.call(t, http.MethodPost, c.path, c.body, nil); w.Code != c.want || o.did != "" {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
}

func TestAddShipmentNote(t *testing.T) {
	for body, want := range map[string][3]string{
		`{"to":"office","text":"Call them"}`:            {"office", "Call them", "false"},
		`{"to":"driver","text":"Wait"}`:                 {"driver", "Wait", "false"},
		`{"to":"driver","text":"Wait","sms":true}`:      {"driver", "Wait", "true"},
		`{"to":"office","text":"Call them","sms":true}`: {"office", "Call them", "false"},
	} {
		o := booked()
		var got api.NoteSent
		read(t, o.call(t, http.MethodPost, o.path("/notes"), body, nil), http.StatusCreated, &got)
		if o.wrote != want || strconv.FormatBool(got.Texted) != want[2] {
			t.Errorf("%s: %v, answered %+v", body, o.wrote, got)
		}
	}
	o := booked()
	if w := o.call(t, http.MethodPost, o.path("/notes"), `{"to":"customer","text":"Hello"}`, nil); w.Code != 400 || !strings.Contains(w.Body.String(), `"to"`) {
		t.Errorf("to someone else: %d %s", w.Code, w.Body)
	}
	if w := o.call(t, http.MethodPost, "/shipments/ET-1/notes", `{"to":"office","text":"Hello"}`, nil); w.Code != 404 {
		t.Errorf("about no load: %d %s", w.Code, w.Body)
	}
}

func TestAssignShipments(t *testing.T) {
	o := booked()
	var got api.AssignShipments200JSONResponse
	read(t, o.call(t, http.MethodPost, "/shipments/assign",
		`{"shipment_ids":["`+o.load.ID.String()+`"],"driver_id":"`+driver.String()+`"}`, nil), http.StatusOK, &got)
	if len(o.ids) != 1 || o.crew != (app.Crew{DriverID: driver.String()}) {
		t.Errorf("asked for %v, %+v", o.ids, o.crew)
	}
	if got.Assigned != 1 || len(got.Shipments) != 2 || got.Shipments[0].Error != nil || got.Shipments[1].TrackingNumber != nil ||
		got.Shipments[1].Error.Code != "not_found" || got.Shipments[1].Error.Message != "Shipment not found." {
		t.Errorf("answered %+v", got)
	}
	read(t, o.call(t, http.MethodPost, "/shipments/assign", `{}`, nil), http.StatusOK, &got)
	if o.crew != (app.Crew{}) {
		t.Errorf("nobody became %+v", o.crew)
	}
}

func TestGetShipmentOptions(t *testing.T) {
	o := booked()
	var got api.GetShipmentOptions200JSONResponse
	read(t, o.call(t, http.MethodGet, "/shipments/options?shipment="+o.load.ID.String(), "", nil), http.StatusOK, &got)
	if o.options != o.load.ID || *got.MostLoads != 2 || got.OfficeTown != "Adama" || !got.TextsCustomer ||
		len(got.Priorities) != len(domain.Priorities) || len(got.Towns) == 0 {
		t.Errorf("answered %+v", got)
	}
	if d := got.Drivers; len(d) != 2 || d[0].DisabledReason != nil || *d[0].VehicleId != truck || d[0].ActiveLoads != 1 ||
		d[1].DisabledReason.Code != domain.CannotTakeLicence || d[1].VehicleId != nil {
		t.Errorf("drivers: %+v", d)
	}
	if v := got.Vehicles; len(v) != 2 || v[0].Type.Code != "tanker" || *v[0].CapacityKg != 9000 ||
		v[1].Type != nil || v[1].CapacityKg != nil {
		t.Errorf("vehicles: %+v", v)
	}
	if w := o.call(t, http.MethodGet, "/shipments/options?shipment=ET-1", "", nil); w.Code != 400 {
		t.Errorf("a load by its number: %d %s", w.Code, w.Body)
	}
}

func TestGetEstimate(t *testing.T) {
	o := booked()
	var got api.GetEstimate200JSONResponse
	read(t, o.call(t, http.MethodGet, "/estimate?from=Adama&to=Hawassa&pickup=2026-12-30T08:00:00%2B03:00", "", nil), http.StatusOK, &got)
	if o.trip != [3]string{"Adama", "Hawassa", "2026-12-30T08:00:00+03:00"} || got.RoadKm != 99 || !got.LeavesAt.Equal(morning) {
		t.Errorf("asked %q, answered %+v", o.trip, got)
	}
	if w := o.call(t, http.MethodGet, "/estimate?from=Adama&from=Mojo&to=Hawassa", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("from two towns: %d %s", w.Code, w.Body)
	}
}

func TestImport(t *testing.T) {
	o := booked()
	var guide api.GetImportGuide200JSONResponse
	read(t, o.call(t, http.MethodGet, "/shipments/import", "", nil), http.StatusOK, &guide)
	if len(guide.Columns) != len(domain.ImportColumns()) || guide.MaxRows != domain.MaxImportRows || !guide.TextsCustomer {
		t.Errorf("the guide: %+v", guide)
	}
	w := o.call(t, http.MethodGet, "/shipments/import/template.csv", "", nil)
	if w.Body.String() != string(domain.ImportTemplate()) || w.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		w.Header().Get("Cache-Control") != "" {
		t.Errorf("the template: %v %q", w.Header(), w.Body)
	}
	var checked api.CheckImport200JSONResponse
	w = o.call(t, http.MethodPost, "/shipments/import/check", "a file", nil)
	read(t, w, http.StatusOK, &checked)
	if o.file != "a file" || checked.Bad != 1 || !strings.Contains(w.Body.String(), `"ignored_columns":[]`) ||
		checked.Rows[0].Origin != "Adama" || len(checked.Rows[0].Problems) != 0 ||
		*checked.Rows[1].Problems[0].Column != "Customer" || checked.Rows[1].Problems[1].Column != nil {
		t.Errorf("checked: %s", w.Body)
	}
	var confirmed api.ConfirmImport201JSONResponse
	read(t, o.call(t, http.MethodPost, "/shipments/import", "this file", nil), http.StatusCreated, &confirmed)
	if o.file != "this file" || confirmed.Booked != 1 || confirmed.Shipments[0].Id != o.load.ID {
		t.Errorf("booked: %+v", confirmed)
	}
	for _, path := range []string{"/shipments/import", "/shipments/import/check"} {
		if w := o.call(t, http.MethodPost, path, "", nil); w.Code != 400 || !strings.Contains(w.Body.String(), "Choose a CSV file.") {
			t.Errorf("%s with nothing: %d %s", path, w.Code, w.Body)
		}
		if w := o.call(t, http.MethodPost, path, strings.Repeat("x", apihttp.MaxBody+1), nil); w.Code != 413 {
			t.Errorf("%s with too much: %d", path, w.Code)
		}
	}
}

// TestFaults: what fails inside isn't told, and isn't answered as done.
func TestFaults(t *testing.T) {
	o := booked()
	o.fails = errors.New("the database is down")
	for path, body := range map[string]string{
		"POST /shipments": booking + "}", "PATCH " + o.path(""): "{}", "POST " + o.path("/assign"): "{}",
		"POST " + o.path("/status"): `{"status":"arrived"}`, "POST " + o.path("/cancel"): "{}",
		"POST " + o.path("/notes"):  `{"to":"office"}`,
		"POST " + o.path("/reopen"): "", "POST /shipments/assign": "{}", "GET /shipments/options": "", "GET /estimate": "",
		"GET /shipments/import": "", "POST /shipments/import": "x", "POST /shipments/import/check": "x",
	} {
		method, path, _ := strings.Cut(path, " ")
		if w := o.call(t, method, path, body, nil); w.Code != 500 || strings.Contains(w.Body.String(), "database") {
			t.Errorf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
	}
}
